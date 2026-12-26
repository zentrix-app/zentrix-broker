// Package registry keeps the live set of brokers: env config merged with the broker_connections table.
package registry

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-broker/internal/config"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/internal/service"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
	"github.com/zentrix-app/zentrix-broker/pkg/core/security"
)

// The additional data binds a ciphertext to its purpose and tenant; it must match auth-svc.
const (
	aadWebhookSecret  = "broker.webhook_secret:"
	aadStatementToken = "broker.statement_token:"

	loadTimeout = 10 * time.Second
)

// Loader reads every tenant with its connection row.
type Loader interface {
	ListBrokerConnections(ctx context.Context) ([]entity.BrokerConnectionRow, error)
}

type broker struct {
	tenantID uuid.UUID
	secret   []byte
	source   *service.StatementSource
	// disabled is why webhooks and pulls are refused; empty when the broker is live.
	disabled string
}

// note is a condition worth one log line when it appears or changes.
type note struct {
	text  string
	isErr bool
}

// Registry serves lookups from an immutable snapshot that Refresh replaces.
type Registry struct {
	env    map[string]broker
	loader Loader
	cipher *security.Cipher
	local  bool
	log    logger.Logger

	snapshot atomic.Pointer[map[string]broker]

	mu        sync.Mutex // serialises Refresh and guards the fields below
	loaded    bool
	stale     bool
	envWarned bool
	notes     map[string]note
}

// New starts from the env config. Without a cipher, rows that carry secrets stay disabled.
func New(cfg *config.Config, loader Loader, cipher *security.Cipher, log logger.Logger) *Registry {
	if log == nil {
		log = logger.NewZapLogger(nil)
	}
	env := make(map[string]broker, len(cfg.Tenants))
	for code, tenantID := range cfg.Tenants {
		b := broker{tenantID: tenantID, secret: cfg.Webhooks[code].Secret}
		if s, ok := cfg.Statements[code]; ok {
			// Config already limits http to loopback.
			if err := checkStatementURL(s.URL, true); err != nil {
				log.Error("broker from env: statement pull is off: "+err.Error(), logger.String("broker", code))
			} else {
				b.source = &service.StatementSource{Code: code, TenantID: s.TenantID, URL: s.URL, Token: s.Token}
			}
		}
		env[code] = b
	}
	r := &Registry{env: env, loader: loader, cipher: cipher, local: cfg.Local, log: log}
	r.snapshot.Store(&env)
	return r
}

// Webhook returns the tenant and secret of a live broker.
func (r *Registry) Webhook(code string) (config.WebhookSource, bool) {
	b, ok := (*r.snapshot.Load())[code]
	if !ok || b.disabled != "" || len(b.secret) == 0 {
		return config.WebhookSource{}, false
	}
	return config.WebhookSource{TenantID: b.tenantID, Secret: b.secret}, true
}

// Tenant resolves a broker code, including disabled brokers (active false).
func (r *Registry) Tenant(code string) (tenantID uuid.UUID, active, ok bool) {
	b, ok := (*r.snapshot.Load())[code]
	return b.tenantID, ok && b.disabled == "", ok
}

// Statement returns the pull source of a live broker.
func (r *Registry) Statement(code string) (service.StatementSource, error) {
	b, ok := (*r.snapshot.Load())[code]
	switch {
	case ok && b.disabled != "":
		return service.StatementSource{}, fmt.Errorf("%w: %s", service.ErrBrokerDisabled, b.disabled)
	case !ok || b.source == nil:
		return service.StatementSource{}, service.ErrUnknownSource
	}
	return *b.source, nil
}

// Statements returns the pull source of every live broker.
func (r *Registry) Statements() map[string]service.StatementSource {
	out := map[string]service.StatementSource{}
	for code, b := range *r.snapshot.Load() {
		if b.disabled == "" && b.source != nil {
			out[code] = *b.source
		}
	}
	return out
}

// Refresh reloads the table. On failure the current snapshot stays in use.
func (r *Registry) Refresh(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	rows, err := r.loader.ListBrokerConnections(ctx)
	// Once the table has been read, its absence is an outage, not an old schema.
	if err != nil && !r.loaded && database.IsUndefinedSchema(err) {
		if !r.envWarned {
			r.log.Warn("only brokers from env are served: the broker_connections table does not exist yet")
			r.envWarned = true
		}
		return nil
	}
	if err != nil {
		return err
	}

	brokers, notes := r.merge(rows)
	r.snapshot.Store(&brokers)
	r.logNotes(notes)
	if !r.loaded {
		r.log.Info("broker connections loaded from the database", logger.Int("brokers", len(brokers)))
		if r.cipher == nil {
			r.log.Warn("DATA_ENCRYPTION_KEY is not set: brokers with secrets in the database stay disabled")
		}
	}
	r.loaded = true
	return nil
}

// Run refreshes until ctx is done.
func (r *Registry) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		err := r.Refresh(ctx)
		if ctx.Err() != nil {
			return
		}
		switch {
		case err != nil && !r.stale:
			r.log.Error("broker connections refresh failed, keeping the last good settings", logger.Error(err))
		case err == nil && r.stale:
			r.log.Info("broker connections refresh recovered")
		}
		r.stale = err != nil
	}
}

// merge applies the rows over env. A connection row replaces every env entry of the same code or tenant,
// so a rotated or disabled broker cannot stay reachable through an old env entry.
func (r *Registry) merge(rows []entity.BrokerConnectionRow) (map[string]broker, map[string]note) {
	out := make(map[string]broker, len(r.env)+len(rows))
	for code, b := range r.env {
		out[code] = b
	}
	notes := map[string]note{}
	for _, row := range rows {
		for code, b := range out {
			if code != row.Code && b.tenantID != row.TenantID {
				continue
			}
			if row.HasConnection {
				delete(out, code)
				if code != row.Code {
					notes[code] = note{text: "env entry ignored: its tenant is configured in the database as " + row.Code, isErr: true}
				}
			} else if row.Status != entity.TenantStatusActive {
				b.disabled = "tenant is " + row.Status
				out[code] = b
				notes[code] = note{text: "webhooks and pulls stopped: " + b.disabled}
			}
		}
		if row.HasConnection {
			b, n := r.open(row)
			out[row.Code] = b
			if n.text != "" {
				notes[row.Code] = n
			}
		}
	}
	return out, notes
}

// open turns a row into a broker; anything unreadable disables that broker only.
func (r *Registry) open(row entity.BrokerConnectionRow) (broker, note) {
	b := broker{tenantID: row.TenantID}
	disable := func(reason string, isErr bool) (broker, note) {
		b.secret, b.source, b.disabled = nil, nil, reason
		return b, note{text: "webhooks and pulls stopped: " + reason, isErr: isErr}
	}
	if row.Status != entity.TenantStatusActive {
		return disable("tenant is "+row.Status, false)
	}
	if !row.Enabled {
		return disable("disabled by an admin", false)
	}

	if r.cipher == nil && (row.WebhookSecretEnc != "" || row.StatementTokenEnc != "") {
		return disable("DATA_ENCRYPTION_KEY is not set", true)
	}
	if row.WebhookSecretEnc != "" {
		secret, err := r.cipher.DecryptWithAAD(row.WebhookSecretEnc, []byte(aadWebhookSecret+row.TenantID.String()))
		if err != nil {
			return disable("stored webhook secret cannot be decrypted", true)
		}
		if len(secret) < config.MinWebhookSecretLen {
			return disable("stored webhook secret is too short", true)
		}
		b.secret = secret
	}
	var token []byte
	if row.StatementTokenEnc != "" {
		var err error
		if token, err = r.cipher.DecryptWithAAD(row.StatementTokenEnc, []byte(aadStatementToken+row.TenantID.String())); err != nil {
			return disable("stored statement token cannot be decrypted", true)
		}
	}

	var n note
	if b.secret == nil {
		n = note{text: "webhooks refused: no webhook secret in the database"}
	}
	if row.StatementURL != "" {
		err := checkStatementURL(row.StatementURL, r.local)
		switch {
		case err != nil:
			n = note{text: "statement pull is off: " + err.Error(), isErr: true}
		case len(token) == 0:
			n = note{text: "statement pull is off: no statement token in the database"}
		default:
			b.source = &service.StatementSource{
				Code: row.Code, TenantID: row.TenantID, URL: row.StatementURL, Token: string(token), Guarded: true,
			}
		}
	}
	return b, n
}

// checkStatementURL hides the parse error because it quotes the URL, which may hold credentials.
func checkStatementURL(raw string, local bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("statement url is invalid")
	}
	return service.ValidateGuardedURL(u, local)
}

func (r *Registry) logNotes(notes map[string]note) {
	for code, n := range notes {
		if r.notes[code] == n {
			continue
		}
		if n.isErr {
			r.log.Error("broker connection: "+n.text, logger.String("broker", code))
		} else {
			r.log.Warn("broker connection: "+n.text, logger.String("broker", code))
		}
	}
	for code := range r.notes {
		if _, still := notes[code]; !still {
			r.log.Info("broker connection: earlier problem cleared", logger.String("broker", code))
		}
	}
	r.notes = notes
}
