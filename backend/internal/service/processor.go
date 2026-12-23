package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
	"github.com/zentrix-app/zentrix-broker/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
)

var (
	ErrAccountOwnerConflict = errors.New("account already belongs to another client")
	ErrAccountTypeChange    = errors.New("account type/currency differs from what was reported before")
	ErrUnknownAccount       = errors.New("account is unknown (no trade or ACCOUNT_UPSERT for it yet)")
	ErrInvalidEnvelope      = errors.New("invalid envelope")
)

// Store persists what the broker reports. It works on the shared database
// (trading_accounts, broker_clients, broker_statements; reads tenant_users).
type Store interface {
	// WithinTransaction runs fn in one transaction; row locks last until it returns.
	WithinTransaction(ctx context.Context, fn func(context.Context) error) error
	UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error
	// FindAccount returns nil, nil when the account is unknown.
	FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	// FindAccountForUpdate is FindAccount plus a row lock (inside WithinTransaction).
	FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	// CreateAccountIfAbsent inserts acc unless the account number exists, and
	// returns the stored row either way (locked when inside a transaction).
	CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error)
	SaveAccount(ctx context.Context, acc *entity.TradingAccount) error
	// FindMembershipByClient returns the membership whose SSO subject is the
	// broker client id, or nil, nil.
	FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error)
	RecordStatement(ctx context.Context, rec *entity.StatementRecord) error
	// StatementHistory returns the tenant's earliest statement_date ("" if none) and PROCESSED/PARTIAL dates since from.
	StatementHistory(ctx context.Context, tenantID uuid.UUID, from string) (string, map[string]bool, error)
	ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error)
}

// LineResult describes a rejected line, so the broker can fix and resend it.
type LineResult struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

// Result summarises a batch. Accepted lines are idempotent, so resending a
// whole batch after fixing the rejected lines is safe.
type Result struct {
	Accepted int          `json:"accepted"`
	Rejected int          `json:"rejected"`
	Errors   []LineResult `json:"errors,omitempty"`
	// Bindings lists the accounts this batch tied to a client or member, for the audit log.
	Bindings []AccountBinding `json:"-"`
}

// AccountBinding is an account that got its owner; its future commission follows that client.
type AccountBinding struct {
	AccountNumber string `json:"account_number"`
	ClientID      string `json:"client_id"`
}

func (r *Result) reject(kind, ref string, err error) {
	r.Rejected++
	r.Errors = append(r.Errors, LineResult{Kind: kind, Ref: ref, Reason: err.Error()})
}

const recordFailureTimeout = 5 * time.Second

// CommitHook runs in the transaction that commits a batch; an error rolls the batch back. rec is nil for CSV uploads.
type CommitHook func(txCtx context.Context, rec *entity.StatementRecord, res *Result) error

func runHooks(ctx context.Context, hooks []CommitHook, rec *entity.StatementRecord, res *Result) error {
	for _, hook := range hooks {
		if err := hook(ctx, rec, res); err != nil {
			return err
		}
	}
	return nil
}

// ProcessorOption configures Processor.
type ProcessorOption func(*Processor)

// WithOutbox configures Transactional Outbox persistence for rebate events.
func WithOutbox(outbox database.OutboxRepository) ProcessorOption {
	return func(p *Processor) {
		p.outboxRepo = outbox
	}
}

// Processor turns broker data into accounts, clients and rebate events.
type Processor struct {
	store      Store
	publisher  messaging.Publisher
	outboxRepo database.OutboxRepository
	logger     logger.Logger
	now        func() time.Time
}

func NewProcessor(store Store, pub messaging.Publisher, log logger.Logger, opts ...ProcessorOption) *Processor {
	p := &Processor{store: store, publisher: pub, logger: log, now: time.Now}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// ProcessWebhook handles a pushed batch. Clawbacks are not accepted here: the
// broker settles them per order on the daily statement.
func (p *Processor) ProcessWebhook(ctx context.Context, tenantID uuid.UUID, env *entity.WebhookEnvelope) (*Result, error) {
	if env.SchemaVersion != entity.SchemaVersion {
		return nil, fmt.Errorf("%w: unsupported schema_version %q", ErrInvalidEnvelope, env.SchemaVersion)
	}
	if len(env.Events) == 0 || len(env.Events) > entity.MaxWebhookEvents {
		return nil, fmt.Errorf("%w: events must contain 1..%d items", ErrInvalidEnvelope, entity.MaxWebhookEvents)
	}

	res := &Result{}
	for _, ev := range env.Events {
		ref := ev.EventID
		var err error
		switch ev.EventType {
		case entity.EventClientUpsert:
			var c entity.ClientUpsert
			if err = decodeStrict(ev.Data, &c); err == nil {
				reportedAt := ev.OccurredAt
				if reportedAt.IsZero() {
					reportedAt = p.now()
				}
				err = p.client(ctx, tenantID, c, reportedAt)
			}
		case entity.EventAccountUpsert:
			var a entity.AccountUpsert
			if err = decodeStrict(ev.Data, &a); err == nil {
				err = p.account(ctx, tenantID, a)
			}
		case entity.EventTradeClosed:
			var t entity.TradeLine
			if err = decodeStrict(ev.Data, &t); err == nil {
				err = p.trade(ctx, tenantID, t)
			}
		default:
			err = fmt.Errorf("unsupported event_type %q", ev.EventType)
		}
		if err != nil {
			if isInfra(err) {
				return nil, err
			}
			res.reject(ev.EventType, ref, err)
			continue
		}
		res.Accepted++
	}
	return res, nil
}

// ProcessStatement handles a daily statement (pulled or uploaded). Lines apply clients -> accounts -> trades ->
// clawbacks, so a clawback finds the account the same statement just reported. Every write commits in one
// transaction with the statement record and hooks, or not at all.
func (p *Processor) ProcessStatement(ctx context.Context, tenantID uuid.UUID, st *entity.Statement, source string, hooks ...CommitHook) (*Result, error) {
	rec := &entity.StatementRecord{
		ID: uuid.New(), TenantID: tenantID, StatementDate: st.StatementDate, Source: source,
		LinesTotal: len(st.Clients) + len(st.Accounts) + len(st.Trades) + len(st.Clawbacks),
		ReceivedAt: p.now().UTC(),
	}
	if err := st.ValidateHeader(); err != nil {
		p.recordFailure(ctx, rec, err)
		return nil, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}

	b := p.newBatch(tenantID)
	err := p.inTx(ctx, func(txCtx context.Context) error {
		if err := b.statement(txCtx, st); err != nil {
			return err
		}
		rec.LinesAccepted, rec.LinesRejected = b.res.Accepted, b.res.Rejected
		rec.Status = entity.StatementProcessed
		if b.res.Rejected > 0 {
			rec.Status = entity.StatementPartial
		}
		if err := p.store.RecordStatement(txCtx, rec); err != nil {
			return err
		}
		return runHooks(txCtx, hooks, rec, b.res)
	})
	if err != nil {
		rec.LinesAccepted, rec.LinesRejected = 0, 0
		p.recordFailure(ctx, rec, err)
		return nil, infra(err)
	}
	return b.res, nil
}

// IngestTrades handles trades from an admin CSV upload, in one transaction with hooks.
func (p *Processor) IngestTrades(ctx context.Context, tenantID uuid.UUID, trades []entity.TradeLine, hooks ...CommitHook) (*Result, error) {
	b := p.newBatch(tenantID)
	err := p.inTx(ctx, func(txCtx context.Context) error {
		if err := b.csv(txCtx, trades); err != nil {
			return err
		}
		return runHooks(txCtx, hooks, nil, b.res)
	})
	if err != nil {
		return nil, infra(err)
	}
	return b.res, nil
}

// ListPartners returns broker-reported partners for the admin choosing the F0.
func (p *Processor) ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error) {
	return p.store.ListPartners(ctx, tenantID)
}

func (p *Processor) client(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return infra(p.store.UpsertClient(ctx, tenantID, c, reportedAt.UTC()))
}

func (p *Processor) account(ctx context.Context, tenantID uuid.UUID, a entity.AccountUpsert) error {
	_, err := p.applyAccount(ctx, tenantID, a)
	return err
}

// applyAccount reports bound when the account got its client or member from this line.
func (p *Processor) applyAccount(ctx context.Context, tenantID uuid.UUID, a entity.AccountUpsert) (bound bool, err error) {
	if err := a.Validate(); err != nil {
		return false, err
	}
	owner, err := p.store.FindMembershipByClient(ctx, tenantID, a.ClientID)
	if err != nil {
		return false, infra(err)
	}

	err = p.inTx(ctx, func(ctx context.Context) error {
		acc, err := p.store.FindAccountForUpdate(ctx, tenantID, a.AccountNumber)
		if err != nil {
			return infra(err)
		}
		if acc == nil {
			fresh := &entity.TradingAccount{
				ID: uuid.New(), TenantID: tenantID, TenantUserID: owner, ExternalClientID: &a.ClientID,
				AccountNumber: a.AccountNumber, Platform: &a.Platform, AccountType: a.AccountType,
				Currency: a.Currency, Status: a.Status,
			}
			if acc, err = p.store.CreateAccountIfAbsent(ctx, fresh); err != nil {
				return infra(err)
			}
			if acc.ID == fresh.ID {
				bound = true
				return nil
			}
		}

		// An account never moves to another client.
		if acc.ExternalClientID != nil && *acc.ExternalClientID != a.ClientID {
			return ErrAccountOwnerConflict
		}
		if acc.TenantUserID != nil && (owner == nil || *acc.TenantUserID != *owner) {
			return ErrAccountOwnerConflict
		}
		if acc.AccountType != a.AccountType || acc.Currency != a.Currency {
			return ErrAccountTypeChange
		}

		bound = acc.ExternalClientID == nil || (acc.TenantUserID == nil && owner != nil)
		acc.ExternalClientID = &a.ClientID
		acc.Platform = &a.Platform
		acc.Status = a.Status
		if acc.TenantUserID == nil {
			acc.TenantUserID = owner
		}
		return infra(p.store.SaveAccount(ctx, acc))
	})
	return bound && err == nil, err
}

// trade handles one webhook trade.
func (p *Processor) trade(ctx context.Context, tenantID uuid.UUID, t entity.TradeLine) error {
	if err := t.Validate(); err != nil {
		return err
	}
	acc, err := p.store.FindAccount(ctx, tenantID, t.AccountNumber)
	if err != nil {
		return infra(err)
	}
	if acc, _, err = p.resolveAccount(ctx, tenantID, acc, t); err != nil {
		return err
	}
	msg, err := p.tradeMessage(tenantID, acc, t)
	if err != nil {
		return err
	}
	return infra(p.emit(ctx, []*database.OutboxMessage{msg}))
}

// resolveAccount completes a found account (nil when unknown): it creates one without an owner when the broker has
// not described it yet, and claims an owner who has logged in since. bound reports such a claim.
func (p *Processor) resolveAccount(ctx context.Context, tenantID uuid.UUID, acc *entity.TradingAccount, t entity.TradeLine) (_ *entity.TradingAccount, bound bool, err error) {
	if acc == nil {
		acc, err = p.store.CreateAccountIfAbsent(ctx, &entity.TradingAccount{
			ID: uuid.New(), TenantID: tenantID, AccountNumber: t.AccountNumber,
			AccountType: entity.AccountTypeFor(t.RebateCurrency), Currency: t.RebateCurrency,
			Status: entity.AccountStatusActive,
		})
		if err != nil {
			return nil, false, infra(err)
		}
	}
	if err := checkTradeCurrency(acc, t); err != nil {
		return acc, false, err
	}

	if acc.TenantUserID == nil && acc.ExternalClientID != nil {
		owner, err := p.store.FindMembershipByClient(ctx, tenantID, *acc.ExternalClientID)
		if err != nil {
			return nil, false, infra(err)
		}
		if owner != nil {
			return p.claimOwner(ctx, acc, owner)
		}
	}
	return acc, false, nil
}

func checkTradeCurrency(acc *entity.TradingAccount, t entity.TradeLine) error {
	if acc.Currency != t.RebateCurrency {
		return fmt.Errorf("rebate_currency %s does not match account currency %s", t.RebateCurrency, acc.Currency)
	}
	return nil
}

// claimOwner sets the member on the locked row, so a concurrent ACCOUNT_UPSERT
// (status, platform) is not overwritten by this stale copy.
func (p *Processor) claimOwner(ctx context.Context, acc *entity.TradingAccount, owner *uuid.UUID) (locked *entity.TradingAccount, bound bool, err error) {
	err = p.inTx(ctx, func(ctx context.Context) error {
		var err error
		if locked, err = p.store.FindAccountForUpdate(ctx, acc.TenantID, acc.AccountNumber); err != nil {
			return infra(err)
		}
		if locked == nil {
			return infra(fmt.Errorf("trading account %s vanished", acc.AccountNumber))
		}
		if locked.TenantUserID != nil {
			return nil
		}
		locked.TenantUserID, bound = owner, true
		return infra(p.store.SaveAccount(ctx, locked))
	})
	if err != nil {
		return nil, false, err
	}
	return locked, bound, nil
}

func (p *Processor) tradeMessage(tenantID uuid.UUID, acc *entity.TradingAccount, t entity.TradeLine) (*database.OutboxMessage, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if acc == nil {
		return nil, ErrUnknownAccount
	}
	if err := checkTradeCurrency(acc, t); err != nil {
		return nil, err
	}
	return p.message(&contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventTrade,
		TenantID:      tenantID,
		Trade: &contracts.TradeClosed{
			TenantUserID:     acc.TenantUserID, // nil: no member yet, the F0 keeps 100%
			TradingAccountID: acc.ID,
			AccountNumber:    acc.AccountNumber,
			Ticket:           t.Ticket,
			Symbol:           strings.ToUpper(t.Symbol),
			Lots:             t.Lots,
			OpenTime:         t.OpenTime,
			CloseTime:        t.CloseTime.UTC(),
			RebateAmount:     t.RebateAmount,
			RebateCurrency:   t.RebateCurrency,
		},
	})
}

func (p *Processor) clawbackMessage(tenantID uuid.UUID, acc *entity.TradingAccount, c entity.ClawbackLine, statementDate string) (*database.OutboxMessage, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if acc == nil {
		return nil, ErrUnknownAccount
	}
	if acc.Currency != c.Currency {
		return nil, fmt.Errorf("currency %s does not match account currency %s", c.Currency, acc.Currency)
	}
	return p.message(&contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventClawback,
		TenantID:      tenantID,
		Clawback: &contracts.RebateClawback{
			ClawbackID:     c.ID(statementDate),
			OriginalTicket: c.OriginalTicket,
			AccountNumber:  acc.AccountNumber,
			Amount:         c.Amount,
			Currency:       c.Currency,
			Reason:         c.Reason,
			StatementDate:  statementDate,
		},
	})
}

func (p *Processor) message(ev *contracts.RebateEvent) (*database.OutboxMessage, error) {
	if err := ev.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	return &database.OutboxMessage{
		ID:        uuid.New(),
		Service:   contracts.ServiceBroker,
		Topic:     contracts.TopicRebateEvents,
		Key:       ev.PartitionKey(),
		Payload:   payload,
		Status:    database.OutboxStatusPending,
		CreatedAt: p.now().UTC(),
	}, nil
}

// emit stores events in the outbox, on the transaction in ctx when there is one; without an outbox it publishes them.
func (p *Processor) emit(ctx context.Context, msgs []*database.OutboxMessage) error {
	if len(msgs) == 0 {
		return nil
	}
	if p.outboxRepo != nil {
		keepOrder(msgs)
		return infra(p.outboxRepo.SaveBatch(ctx, nil, msgs))
	}
	if p.publisher == nil {
		return infra(errors.New("no message publisher configured"))
	}
	for _, msg := range msgs {
		if err := p.publisher.Publish(ctx, msg.Topic, msg.Key, msg.Payload); err != nil {
			return infra(err)
		}
	}
	return nil
}

// keepOrder makes timestamps strictly increase at PostgreSQL's microsecond precision, since the outbox publishes by created_at.
func keepOrder(msgs []*database.OutboxMessage) {
	for i, msg := range msgs {
		msg.CreatedAt = msg.CreatedAt.Truncate(time.Microsecond)
		if i > 0 && !msg.CreatedAt.After(msgs[i-1].CreatedAt) {
			msg.CreatedAt = msgs[i-1].CreatedAt.Add(time.Microsecond)
		}
	}
}

// recordFailure runs outside the failed transaction and survives a cancelled request.
func (p *Processor) recordFailure(ctx context.Context, rec *entity.StatementRecord, cause error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordFailureTimeout)
	defer cancel()
	msg := cause.Error()
	// An unusable date cannot be stored, or would distort the backfill history.
	if _, err := entity.ParseStatementDate(rec.StatementDate); err != nil {
		if p.logger != nil {
			p.logger.Warn("statement refused", logger.String("tenant_id", rec.TenantID.String()), logger.Error(cause))
		}
		return
	}
	rec.Status, rec.Error = entity.StatementFailed, &msg
	if err := p.store.RecordStatement(ctx, rec); err != nil && p.logger != nil {
		p.logger.Error("record failed statement", logger.Error(err))
	}
}

// infraError marks database / broker failures: the whole request fails (5xx)
// so the sender retries, instead of the line being reported as bad data.
type infraError struct{ err error }

func (e *infraError) Error() string { return e.err.Error() }
func (e *infraError) Unwrap() error { return e.err }

func infra(err error) error {
	if err == nil {
		return nil
	}
	return &infraError{err}
}

// inTx runs fn in a store transaction; a begin/commit failure is infra.
func (p *Processor) inTx(ctx context.Context, fn func(context.Context) error) error {
	var fnErr error
	err := p.store.WithinTransaction(ctx, func(ctx context.Context) error {
		fnErr = fn(ctx)
		return fnErr
	})
	if fnErr != nil {
		return fnErr
	}
	return infra(err)
}

func isInfra(err error) bool {
	var ie *infraError
	return errors.As(err, &ie)
}

// decodeStrict rejects unknown fields so a typo in a field name is reported
// instead of silently zeroing the value.
func decodeStrict(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid data: %v", err)
	}
	return nil
}
