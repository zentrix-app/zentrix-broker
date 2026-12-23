package registry

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-broker/internal/config"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/internal/service"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
	"github.com/zentrix-app/zentrix-broker/pkg/core/security"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// Produced by zentrix-backend-go/pkg/core/security.Cipher for tenantA with key bytes 0..31.
const (
	vectorKey           = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	vectorWebhookSecret = "v1:NWuJ0AMjkr7iJWJeQiOTnVKYJfB59g4SndpaNFucFOB3zT4rkV1dV7C1qhfM5eShmE2VJNWQrAj9IHNxR0C483hAlZI"
	vectorToken         = "v1:iSFXBltZd3H_LQ1Ok86HvD7AsG6tAH4lELatfxAnW1NQZXGy5ZzTtEzb8n5c8OmGnXQFYw"
)

var (
	tenantA   = uuid.MustParse("00000000-0000-0000-0000-00000000e001")
	tenantB   = uuid.MustParse("00000000-0000-0000-0000-00000000e002")
	envSecret = bytes.Repeat([]byte("e"), 40)
)

type fakeLoader struct {
	rows []entity.BrokerConnectionRow
	err  error
}

func (f *fakeLoader) ListBrokerConnections(context.Context) ([]entity.BrokerConnectionRow, error) {
	return f.rows, f.err
}

func envConfig() *config.Config {
	return &config.Config{
		Webhooks:   map[string]config.WebhookSource{"exness": {TenantID: tenantA, Secret: envSecret}},
		Statements: map[string]config.StatementSourceConfig{"exness": {TenantID: tenantA, URL: "http://localhost:1/s", Token: "env"}},
		Tenants:    map[string]uuid.UUID{"exness": tenantA},
	}
}

func setup(t *testing.T, rows ...entity.BrokerConnectionRow) (*Registry, *fakeLoader, *security.Cipher, *observer.ObservedLogs) {
	t.Helper()
	c, err := security.NewCipherFromBase64(vectorKey)
	require.NoError(t, err)
	core, logs := observer.New(zapcore.InfoLevel)
	loader := &fakeLoader{rows: rows}
	return New(envConfig(), loader, c, logger.NewZapLogger(zap.New(core))), loader, c, logs
}

func rowA() entity.BrokerConnectionRow {
	return entity.BrokerConnectionRow{
		TenantID: tenantA, Code: "exness", Status: "ACTIVE", HasConnection: true, Enabled: true,
		WebhookSecretEnc: vectorWebhookSecret, StatementURL: "https://broker.example/s", StatementTokenEnc: vectorToken,
	}
}

func TestDatabaseRowWinsAndOpensMonolithCiphertext(t *testing.T) {
	r, _, _, _ := setup(t, rowA())
	require.NoError(t, r.Refresh(context.Background()))
	w, ok := r.Webhook("exness")
	require.True(t, ok)
	require.Equal(t, "monolith-webhook-secret-0123456789abcdef", string(w.Secret))
	s, err := r.Statement("exness")
	require.NoError(t, err)
	require.Equal(t, "monolith-statement-token", s.Token)
	require.True(t, s.Guarded)
}

func TestSuspendedOrDisabledStopsEnvBroker(t *testing.T) {
	disabled := rowA()
	disabled.Enabled = false
	suspended := rowA()
	suspended.Status = "SUSPENDED"
	for name, row := range map[string]entity.BrokerConnectionRow{
		"disabled row":             disabled,
		"suspended with a row":     suspended,
		"suspended without a row":  {TenantID: tenantA, Code: "exness", Status: "SUSPENDED", Enabled: true},
		"disabled tenant, no row":  {TenantID: tenantA, Code: "exness", Status: "DISABLED", Enabled: true},
		"env code differs from db": {TenantID: tenantA, Code: "renamed", Status: "SUSPENDED", Enabled: true},
	} {
		t.Run(name, func(t *testing.T) {
			r, loader, _, _ := setup(t, row)
			require.NoError(t, r.Refresh(context.Background()))
			_, ok := r.Webhook("exness")
			require.False(t, ok)
			_, err := r.Statement("exness")
			require.ErrorIs(t, err, service.ErrBrokerDisabled)
			require.Empty(t, r.Statements())
			_, active, known := r.Tenant("exness")
			require.True(t, known)
			require.False(t, active)

			loader.rows = nil
			require.NoError(t, r.Refresh(context.Background()))
			_, ok = r.Webhook("exness")
			require.True(t, ok, "the env entry must return unchanged")
		})
	}
}

func TestRowReplacesEnvAliasOfTheSameTenant(t *testing.T) {
	row := rowA()
	row.Code = "exness-new"
	r, _, _, _ := setup(t, row)
	require.NoError(t, r.Refresh(context.Background()))
	_, ok := r.Webhook("exness")
	require.False(t, ok, "the old env secret must not outlive the database row")
	_, ok = r.Webhook("exness-new")
	require.True(t, ok)
}

func TestBadRowDisablesOnlyThatBroker(t *testing.T) {
	r, loader, c, logs := setup(t)
	short, err := c.EncryptWithAAD([]byte("short"), []byte(aadWebhookSecret+tenantA.String()))
	require.NoError(t, err)
	empty, err := c.EncryptWithAAD(nil, []byte(aadWebhookSecret+tenantA.String()))
	require.NoError(t, err)
	goodSecret, err := c.EncryptWithAAD(bytes.Repeat([]byte("b"), 40), []byte(aadWebhookSecret+tenantB.String()))
	require.NoError(t, err)
	good := entity.BrokerConnectionRow{TenantID: tenantB, Code: "xm", Status: "ACTIVE", HasConnection: true, Enabled: true, WebhookSecretEnc: goodSecret}

	for name, mutate := range map[string]func(*entity.BrokerConnectionRow){
		"garbage secret":           func(r *entity.BrokerConnectionRow) { r.WebhookSecretEnc = "plain" },
		"secret of another tenant": func(r *entity.BrokerConnectionRow) { r.WebhookSecretEnc = goodSecret },
		"token used as secret":     func(r *entity.BrokerConnectionRow) { r.WebhookSecretEnc = vectorToken },
		"unreadable token":         func(r *entity.BrokerConnectionRow) { r.StatementTokenEnc = "v1:AAAA" },
		"short secret":             func(r *entity.BrokerConnectionRow) { r.WebhookSecretEnc = short },
		"empty secret":             func(r *entity.BrokerConnectionRow) { r.WebhookSecretEnc = empty },
	} {
		t.Run(name, func(t *testing.T) {
			bad := rowA()
			mutate(&bad)
			loader.rows = []entity.BrokerConnectionRow{bad, good}
			require.NoError(t, r.Refresh(context.Background()))
			_, ok := r.Webhook("exness")
			require.False(t, ok, "must not fall back to the env secret")
			_, err := r.Statement("exness")
			require.ErrorIs(t, err, service.ErrBrokerDisabled)
			_, ok = r.Webhook("xm")
			require.True(t, ok)
		})
	}

	logs.TakeAll()
	require.NoError(t, r.Refresh(context.Background()))
	require.Zero(t, logs.Len(), "an unchanged problem is logged once")
}

func TestStatementURLRules(t *testing.T) {
	for _, bad := range []string{
		"http://broker.example/s", "ftp://x/s", "https://", "https://user:hunter2@broker.example/s", "file:///etc/passwd",
		"https://api.fİnbroker.com/s", "https://api.f%C4%B0nbroker.com/s", "https://%61pi.broker.example/s",
		"https://broker.example/s#hunter2", "https://user:hunter2@%61pi.broker.example/s",
	} {
		row := rowA()
		row.StatementURL = bad
		r, _, _, logs := setup(t, row)
		require.NoError(t, r.Refresh(context.Background()))
		_, err := r.Statement("exness")
		require.ErrorIs(t, err, service.ErrUnknownSource, bad)
		require.Empty(t, r.Statements(), bad)
		_, ok := r.Webhook("exness")
		require.True(t, ok, "webhooks do not depend on the statement url")
		requirePullOffError(t, logs, bad)
	}
}

func TestEnvStatementURLRules(t *testing.T) {
	const tenant = "00000000-0000-0000-0000-00000000e001"
	for _, bad := range []string{
		"https://api.fİnbroker.com/s", "https://api.f%C4%B0nbroker.com/s", "https://finｂroker.com/s", "http://ſim.localhost/s",
		"https://user:hunter2@broker.example/s", "https://broker.example/s#hunter2",
	} {
		// Through the real parser, because it rewrites the URL.
		sources, err := config.ParseStatementSources("exness|" + tenant + "|" + bad + "|env")
		require.NoError(t, err, bad)
		cfg := envConfig()
		cfg.Statements = sources
		core, logs := observer.New(zapcore.InfoLevel)
		r := New(cfg, &fakeLoader{}, nil, logger.NewZapLogger(zap.New(core)))
		requirePullOffError(t, logs, bad)
		for range 2 { // before and after a refresh
			_, err = r.Statement("exness")
			require.ErrorIs(t, err, service.ErrUnknownSource, bad)
			require.Empty(t, r.Statements(), bad)
			_, ok := r.Webhook("exness")
			require.True(t, ok, bad)
			require.NoError(t, r.Refresh(context.Background()))
		}
	}
	// An ASCII percent-encoded host does not parse at all, so startup is refused.
	_, err := config.ParseStatementSources("exness|" + tenant + "|https://%61pi.broker.example/s|env")
	require.Error(t, err)
}

func requirePullOffError(t *testing.T, logs *observer.ObservedLogs, bad string) {
	t.Helper()
	errs := logs.FilterLevelExact(zapcore.ErrorLevel).All()
	require.Len(t, errs, 1, bad)
	require.Contains(t, errs[0].Message, "statement pull is off: statement url")
	require.NotContains(t, errs[0].Message, "hunter2")
}

func TestKeepsLastGoodSnapshot(t *testing.T) {
	row := rowA()
	row.Status = "SUSPENDED"
	r, loader, _, _ := setup(t, row)
	require.NoError(t, r.Refresh(context.Background()))
	for _, failure := range []error{errors.New("connection refused"), &pgconn.PgError{Code: "42P01"}} {
		loader.err = failure
		require.Error(t, r.Refresh(context.Background()))
		_, ok := r.Webhook("exness")
		require.False(t, ok, "an outage must not revive a suspended broker")
	}
}

func TestMissingTableServesEnvUntilTheMigrationLands(t *testing.T) {
	r, loader, _, logs := setup(t)
	loader.err = &pgconn.PgError{Code: "42P01"}
	for range 3 {
		require.NoError(t, r.Refresh(context.Background()))
	}
	require.Equal(t, 1, logs.Len(), "one warning only")
	w, ok := r.Webhook("exness")
	require.True(t, ok)
	require.Equal(t, envSecret, w.Secret)
	s, err := r.Statement("exness")
	require.NoError(t, err)
	require.False(t, s.Guarded)

	loader.err, loader.rows = nil, []entity.BrokerConnectionRow{rowA()}
	require.NoError(t, r.Refresh(context.Background()))
	s, err = r.Statement("exness")
	require.NoError(t, err)
	require.True(t, s.Guarded)
}

func TestMissingKeyStillHonoursStatusAndEnabled(t *testing.T) {
	disabled := rowA()
	disabled.Enabled = false
	disabled.WebhookSecretEnc, disabled.StatementTokenEnc = "", ""
	for name, tc := range map[string]struct {
		row    entity.BrokerConnectionRow
		reason string
	}{
		"suspended, no row": {entity.BrokerConnectionRow{TenantID: tenantA, Code: "exness", Status: "SUSPENDED"}, "SUSPENDED"},
		"disabled row":      {disabled, "disabled by an admin"},
		"row with secrets":  {rowA(), "DATA_ENCRYPTION_KEY is not set"},
	} {
		t.Run(name, func(t *testing.T) {
			core, logs := observer.New(zapcore.InfoLevel)
			loader := &fakeLoader{rows: []entity.BrokerConnectionRow{tc.row}}
			r := New(envConfig(), loader, nil, logger.NewZapLogger(zap.New(core)))
			require.NoError(t, r.Refresh(context.Background()))
			_, ok := r.Webhook("exness")
			require.False(t, ok, "must not fall back to env")
			_, err := r.Statement("exness")
			require.ErrorIs(t, err, service.ErrBrokerDisabled)
			require.ErrorContains(t, err, tc.reason)
			require.NotZero(t, logs.FilterMessageSnippet(tc.reason).Len())

			loader.rows = []entity.BrokerConnectionRow{{TenantID: tenantA, Code: "exness", Status: "ACTIVE", Enabled: true}}
			require.NoError(t, r.Refresh(context.Background()))
			_, ok = r.Webhook("exness")
			require.True(t, ok, "env brokers without a row keep working")
		})
	}
}
