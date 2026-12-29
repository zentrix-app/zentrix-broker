package service

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
)

var (
	ErrFailureNotOpen = errors.New("ingest_failure_not_open")
	ErrFailureWallet  = errors.New("wallet failures are retried through the wallet service")
)

const (
	maxFailureReason = 500
	// usdScale matches wallet-svc, which truncates every USD amount to it.
	usdScale = 6
)

// ingestLog collects the outcome of every line of a batch. A line reported twice keeps its last outcome.
type ingestLog struct {
	outcomes map[entity.LineKey]*entity.IngestFailure // nil: accepted
	amounts  map[entity.LineKey]decimal.Decimal
}

func newIngestLog() *ingestLog {
	return &ingestLog{outcomes: map[entity.LineKey]*entity.IngestFailure{}, amounts: map[entity.LineKey]decimal.Decimal{}}
}

func (l *ingestLog) accept(key entity.LineKey) { l.outcomes[key] = nil }

// amount notes an accepted trade or clawback; the wallet pays the first of two equal tickets, so the first amount stays.
func (l *ingestLog) amount(key entity.LineKey, value decimal.Decimal, currency string) {
	if _, dup := l.amounts[key]; !dup {
		l.amounts[key] = entity.ToUsd(value, currency).Truncate(usdScale)
	}
}

func (l *ingestLog) refuse(key entity.LineKey, line any, cause error) error {
	raw, err := json.Marshal(line)
	if err != nil {
		return infra(fmt.Errorf("encode refused line: %w", err))
	}
	key.Ref = failureRef(key.Ref, raw)
	l.outcomes[key] = &entity.IngestFailure{LineKey: key, Payload: storedPayload(raw), Reason: clipText(cause.Error(), maxFailureReason)}
	return nil
}

func (l *ingestLog) acceptedOnly() *ingestLog {
	out := newIngestLog()
	for key, f := range l.outcomes {
		if f == nil {
			out.accept(key)
		}
	}
	return out
}

func (l *ingestLog) split() (accepted []entity.LineKey, refused []entity.IngestFailure) {
	for key, f := range l.outcomes {
		if f == nil {
			accepted = append(accepted, key)
		} else {
			refused = append(refused, *f)
		}
	}
	return accepted, refused
}

// saveIngestLog stores the log on the transaction in ctx. It is the last step that takes row locks. date is empty
// outside statements. Before migration 000029 it does nothing, so data keeps flowing.
func (p *Processor) saveIngestLog(ctx context.Context, tenantID uuid.UUID, source, date string, log *ingestLog) error {
	ready, err := p.store.IngestReady(ctx)
	if err != nil {
		return infra(err)
	}
	if !ready {
		if p.logger != nil && p.warnedIngest.CompareAndSwap(false, true) {
			p.logger.Warn("refused lines are not stored: run the monolith's cmd/migrate (000029)", logger.String("tenant_id", tenantID.String()))
		}
		return nil
	}
	if err := p.saveStatementLines(ctx, tenantID, date, log); err != nil {
		return err
	}
	accepted, refused := log.split()
	return infra(p.store.SettleIngest(ctx, tenantID, source, date, accepted, refused))
}

// saveStatementLines does nothing without a date: webhook and CSV lines join no statement.
func (p *Processor) saveStatementLines(ctx context.Context, tenantID uuid.UUID, date string, log *ingestLog) error {
	if date == "" {
		return nil
	}
	lines := make([]entity.StatementLine, 0, len(log.amounts))
	for key, usd := range log.amounts {
		lines = append(lines, entity.StatementLine{LineKey: key, AmountUSD: usd})
	}
	return infra(p.store.SaveStatementLines(ctx, tenantID, date, lines))
}

// FindIngestFailure returns nil, nil when the row does not exist.
func (p *Processor) FindIngestFailure(ctx context.Context, id uuid.UUID) (*entity.IngestFailure, error) {
	f, err := p.store.FindIngestFailure(ctx, id)
	return f, infra(err)
}

// RetryIngestFailure processes a refused line again. A line refused once more is in the result, not in the error.
func (p *Processor) RetryIngestFailure(ctx context.Context, f *entity.IngestFailure, adminID uuid.UUID, hook func(context.Context, *Result) error) (*Result, error) {
	if f.Source == entity.IngestSourceWallet {
		return nil, ErrFailureWallet
	}
	if f.Status != entity.IngestOpen {
		return nil, ErrFailureNotOpen
	}
	raw, err := originalPayload(f.Payload)
	if err != nil {
		return nil, infra(fmt.Errorf("stored payload of ingest failure %s: %w", f.ID, err))
	}

	b := p.newBatch(f.TenantID)
	err = p.inTx(ctx, func(ctx context.Context) error {
		if err := b.stored(ctx, f, raw); err != nil {
			return err
		}
		if err := p.settleRetry(ctx, f, adminID, b); err != nil {
			return err
		}
		return infra(hook(ctx, b.res))
	})
	if err != nil {
		return nil, err
	}
	return b.res, nil
}

// stored processes the original line or event of a failure.
func (b *batch) stored(ctx context.Context, f *entity.IngestFailure, raw []byte) error {
	if f.Source == entity.IngestSourceStatement {
		st, err := singleLine(f, raw)
		if err != nil {
			return infra(err)
		}
		return b.statement(ctx, st)
	}
	var ev entity.WebhookEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return infra(err)
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = f.CreatedAt // a late retry must not pass off old data as new
	}
	if err := b.webhookEvent(ctx, ev); err != nil {
		return err
	}
	return b.emitTreeChanged(ctx)
}

// settleRetry closes the failure or counts one more refusal. ErrFailureNotOpen means someone closed it meanwhile, so
// nothing of this retry may be kept.
func (p *Processor) settleRetry(ctx context.Context, f *entity.IngestFailure, adminID uuid.UUID, b *batch) error {
	if b.res.Rejected > 0 {
		open, err := p.store.CountIngestAttempt(ctx, f.TenantID, f.ID, clipText(b.res.Errors[0].Reason, maxFailureReason))
		return stillOpen(open, err)
	}
	if err := p.saveStatementLines(ctx, f.TenantID, f.StatementDate, b.log); err != nil {
		return err
	}
	// Before SettleIngest, which would close this row without naming the admin.
	open, err := p.store.ResolveIngestFailure(ctx, f.TenantID, f.ID, adminID)
	if err := stillOpen(open, err); err != nil {
		return err
	}
	accepted, _ := b.log.split()
	return infra(p.store.SettleIngest(ctx, f.TenantID, f.Source, f.StatementDate, accepted, nil))
}

func stillOpen(open bool, err error) error {
	if err == nil && !open {
		return ErrFailureNotOpen
	}
	return infra(err)
}

// singleLine rebuilds the statement of one stored line.
func singleLine(f *entity.IngestFailure, raw []byte) (*entity.Statement, error) {
	st := &entity.Statement{SchemaVersion: entity.SchemaVersion, StatementDate: f.StatementDate}
	switch f.Kind {
	case entity.LineClient:
		st.Clients = make([]entity.ClientUpsert, 1)
		return st, json.Unmarshal(raw, &st.Clients[0])
	case entity.LineAccount:
		st.Accounts = make([]entity.AccountUpsert, 1)
		return st, json.Unmarshal(raw, &st.Accounts[0])
	case entity.LineTrade:
		st.Trades = make([]entity.TradeLine, 1)
		return st, json.Unmarshal(raw, &st.Trades[0])
	case entity.LineClawback:
		st.Clawbacks = make([]entity.ClawbackLine, 1)
		return st, json.Unmarshal(raw, &st.Clawbacks[0])
	default:
		return nil, fmt.Errorf("unknown line kind %q", f.Kind)
	}
}

// eventKey finds what a webhook event is about, even when its data is malformed.
func eventKey(ev entity.WebhookEvent) entity.LineKey {
	var data struct {
		Ticket         json.RawMessage `json:"ticket"`
		OriginalTicket json.RawMessage `json:"original_ticket"`
		AccountNumber  json.RawMessage `json:"account_number"`
		ClientID       json.RawMessage `json:"client_id"`
	}
	_ = json.Unmarshal(ev.Data, &data)
	ref := func(raw json.RawMessage) string {
		var s string
		if len(raw) > 0 && (raw[0] == '-' || raw[0] >= '0' && raw[0] <= '9') {
			s = string(raw) // sent as a number: the corrected event carries the same digits as text
		} else {
			_ = json.Unmarshal(raw, &s)
		}
		return cmp.Or(s, ev.EventID)
	}
	switch ev.EventType {
	case entity.EventClientUpsert:
		return entity.LineKey{Kind: entity.LineClient, Ref: ref(data.ClientID)}
	case entity.EventAccountUpsert:
		return entity.LineKey{Kind: entity.LineAccount, Ref: ref(data.AccountNumber)}
	case entity.EventTradeClosed:
		return entity.LineKey{Kind: entity.LineTrade, Ref: ref(data.Ticket)}
	}
	// An unsupported event keeps its own id: accepting a trade says nothing about, say, a recall sent for it.
	kind := entity.LineClient
	switch {
	case data.OriginalTicket != nil:
		kind = entity.LineClawback
	case data.Ticket != nil:
		kind = entity.LineTrade
	case data.AccountNumber != nil:
		kind = entity.LineAccount
	}
	return entity.LineKey{Kind: kind, Ref: ev.EventID}
}

// failureRef returns ref when the column can hold it, otherwise a readable prefix made unique by the line's hash.
func failureRef(ref string, line []byte) string {
	if strings.TrimSpace(ref) != "" && storableText(ref) && utf8.RuneCountInString(ref) <= entity.MaxLineRef {
		return ref
	}
	sum := sha256.Sum256(line)
	return clipText(ref, 60) + "#" + hex.EncodeToString(sum[:8])
}

func storableText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

func clipText(s string, n int) string {
	r := []rune(strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "?"))
	return string(r[:min(len(r), n)])
}

// wrappedPayload holds a line that JSONB cannot: it refuses NUL, lone surrogates and huge numbers.
type wrappedPayload struct {
	Raw []byte `json:"raw_base64"`
}

func storedPayload(raw []byte) []byte {
	if storableJSON(raw) {
		return raw
	}
	wrapped, _ := json.Marshal(wrappedPayload{Raw: raw})
	return wrapped
}

func originalPayload(stored []byte) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(stored, &fields); err != nil {
		return nil, err
	}
	if _, wrapped := fields["raw_base64"]; !wrapped {
		return stored, nil
	}
	var w wrappedPayload
	err := json.Unmarshal(stored, &w)
	return w.Raw, err
}

// storableJSON reports whether PostgreSQL accepts raw, which must be valid JSON, as JSONB.
func storableJSON(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return true
		}
		if err != nil {
			return false
		}
		switch v := tok.(type) {
		case string:
			// The decoder turns a lone surrogate into U+FFFD.
			if strings.ContainsRune(v, 0) || strings.ContainsRune(v, utf8.RuneError) {
				return false
			}
		case json.Number:
			if len(v) > 1000 {
				return false
			}
			if i := strings.IndexAny(string(v), "eE"); i >= 0 {
				if exp, err := strconv.Atoi(string(v[i+1:])); err != nil || exp > 1000 || exp < -1000 {
					return false
				}
			}
		}
	}
}
