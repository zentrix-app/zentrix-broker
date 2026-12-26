//go:build pgintegration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
)

type failureRow struct {
	ID                         uuid.UUID
	Source, Kind, Date, Status string
	Attempts                   int
	Payload, Reason            string
}

func failures(t *testing.T, pool *pgxpool.Pool, tenant uuid.UUID, ref string) (out []failureRow) {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT id, source, kind, COALESCE(statement_date::text, ''), status, attempts, payload::text, reason
		FROM ingest_failures WHERE tenant_id = $1 AND ref = $2 ORDER BY created_at`, tenant, ref)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var f failureRow
		require.NoError(t, rows.Scan(&f.ID, &f.Source, &f.Kind, &f.Date, &f.Status, &f.Attempts, &f.Payload, &f.Reason))
		out = append(out, f)
	}
	require.NoError(t, rows.Err())
	return out
}

func scan[T any](t *testing.T, pool *pgxpool.Pool, sql string, args ...any) (v T) {
	t.Helper()
	require.NoError(t, pool.QueryRow(context.Background(), sql, args...).Scan(&v))
	return v
}

func addAdmin(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := pool.Exec(context.Background(), `INSERT INTO admins (id, email, password_hash, role) VALUES ($1, $2, 'x', 'SUPER_ADMIN')`, id, id.String()+"@x")
	require.NoError(t, err)
	return id
}

func noHook(context.Context, *Result) error { return nil }

func TestPG_StatementLinesAndRefusedLines(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	p := outboxProcessor(pool)

	bad := trade("T-3", "1", "7", "USD")
	bad.Lots = decimal.Zero
	st := statement([]entity.TradeLine{trade("T-1", "1", "10.5", "USD"), trade("T-2", "2", "0.000199", "USC"), bad, trade("T-1", "1", "99", "USD")},
		[]entity.ClawbackLine{
			{OriginalTicket: "T-1", AccountNumber: "1", Amount: decimal.NewFromInt(2), Currency: "USD", Reason: "OTHER"},
			{OriginalTicket: "T-8", AccountNumber: "later", Amount: decimal.NewFromInt(3), Currency: "USD", Reason: "OTHER"},
		})
	res, err := p.ProcessStatement(ctx, tenant, st, entity.StatementSourcePull)
	require.NoError(t, err)
	require.Equal(t, 2, res.Rejected)

	lines := scan[string](t, pool, `SELECT string_agg(kind || ' ' || ref || ' ' || statement_date || ' ' || amount_usd, ', ' ORDER BY kind DESC, ref)
		FROM broker_statement_lines WHERE tenant_id = $1`, tenant)
	require.Equal(t, "TRADE T-1 2026-10-22 10.500000, TRADE T-2 2026-10-22 0.000001, CLAWBACK CB-2026-10-22-T-1 2026-10-22 2.000000", lines)

	got := failures(t, pool, tenant, "T-3")
	require.Len(t, got, 1)
	require.Equal(t, []any{"STATEMENT", "TRADE", "2026-10-22", "OPEN", 1}, []any{got[0].Source, got[0].Kind, got[0].Date, got[0].Status, got[0].Attempts})
	require.Contains(t, got[0].Reason, "lots must be positive")
	var stored entity.TradeLine
	require.NoError(t, json.Unmarshal([]byte(got[0].Payload), &stored))
	require.Equal(t, "T-3", stored.Ticket)
	require.True(t, stored.RebateAmount.Equal(decimal.NewFromInt(7)))
	require.True(t, stored.CloseTime.Equal(closeAt))

	require.JSONEq(t, `{"statement_date":"2026-10-22","status":"PARTIAL","lines_accepted":4,"lines_rejected":2}`,
		scan[string](t, pool, `SELECT (convert_from(payload, 'UTF8')::jsonb->'data')::text FROM outbox_messages
			WHERE service = 'broker-svc' AND topic = 'partner-events' AND convert_from(payload, 'UTF8')::jsonb->>'tenant_id' = $1`, tenant.String()))

	// The same day again: one more attempt on the same row, no second row.
	_, err = p.ProcessStatement(ctx, tenant, st, entity.StatementSourcePull)
	require.NoError(t, err)
	got = failures(t, pool, tenant, "T-3")
	require.Len(t, got, 1)
	require.Equal(t, 2, got[0].Attempts)

	// The broker corrects the line by webhook.
	fixed := trade("T-3", "1", "7", "USD")
	webhook := &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: []entity.WebhookEvent{event(t, entity.EventTradeClosed, fixed)}}
	_, err = p.ProcessWebhook(ctx, tenant, webhook)
	require.NoError(t, err)
	require.Equal(t, "RESOLVED", failures(t, pool, tenant, "T-3")[0].Status)

	// Ignored data stays closed while it is unchanged, and comes back when it changes.
	const clawback = "CB-2026-10-22-T-8"
	_, err = pool.Exec(ctx, `UPDATE ingest_failures SET status = 'IGNORED' WHERE tenant_id = $1 AND ref = $2`, tenant, clawback)
	require.NoError(t, err)
	_, err = p.ProcessStatement(ctx, tenant, st, entity.StatementSourcePull)
	require.NoError(t, err)
	require.Len(t, failures(t, pool, tenant, clawback), 1)
	st.Clawbacks[1].Amount = decimal.NewFromInt(4)
	st.Totals.ClawbackTotalUsd = decimal.NewFromInt(6)
	_, err = p.ProcessStatement(ctx, tenant, st, entity.StatementSourcePull)
	require.NoError(t, err)
	require.Len(t, failures(t, pool, tenant, clawback), 2)
}

func TestPG_RetryRefusedLines(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	p := outboxProcessor(pool)
	admin := addAdmin(t, pool)
	retry := func(ref string, hook func(context.Context, *Result) error) (*Result, error) {
		f, err := p.FindIngestFailure(ctx, failures(t, pool, tenant, ref)[0].ID)
		require.NoError(t, err)
		return p.RetryIngestFailure(ctx, f, admin, hook)
	}

	_, err := p.ProcessStatement(ctx, tenant, statement(nil, []entity.ClawbackLine{
		{ClawbackID: "CB-9", OriginalTicket: "T-9", AccountNumber: "900", Amount: decimal.NewFromInt(3), Currency: "USD", Reason: "FRAUD"},
	}), entity.StatementSourcePull)
	require.NoError(t, err)
	nul := event(t, entity.EventClientUpsert, entity.ClientUpsert{ClientID: "nul\x00"})
	unsupported := entity.WebhookEvent{EventID: "ev-recall", EventType: "REBATE_CLAWBACK", Data: json.RawMessage(`{"original_ticket":"T-9"}`)}
	res, err := p.ProcessWebhook(ctx, tenant, &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: []entity.WebhookEvent{
		event(t, entity.EventTradeClosed, trade("T-1", "900", "5", "USC")), event(t, entity.EventTradeClosed, trade("T-2", "900", "5", "USD")), nul, unsupported,
	}})
	require.NoError(t, err)
	require.Equal(t, 3, res.Rejected)
	require.Equal(t, "CLAWBACK", failures(t, pool, tenant, "ev-recall")[0].Kind)

	// Account 900 is USC now, so the USD trade and the USD clawback stay refused.
	for _, ref := range []string{"T-2", "CB-9"} {
		res, err := retry(ref, noHook)
		require.NoError(t, err)
		require.Equal(t, 1, res.Rejected)
		row := failures(t, pool, tenant, ref)[0]
		require.Equal(t, []any{"OPEN", 2}, []any{row.Status, row.Attempts})
		require.Contains(t, row.Reason, "does not match account currency")
	}

	const events = `SELECT COUNT(*)::int FROM outbox_messages WHERE key = $1`
	key := tenant.String() + ":900"
	require.Equal(t, 1, scan[int](t, pool, events, key))
	_, err = pool.Exec(ctx, `UPDATE trading_accounts SET currency = 'USD', account_type = 'STANDARD' WHERE tenant_id = $1`, tenant)
	require.NoError(t, err)

	// A retry whose audit row fails leaves nothing.
	_, err = retry("CB-9", func(context.Context, *Result) error { return errors.New("audit failed") })
	require.Error(t, err)
	require.Equal(t, 1, scan[int](t, pool, events, key))

	for _, ref := range []string{"T-2", "CB-9"} {
		stale, err := p.FindIngestFailure(ctx, failures(t, pool, tenant, ref)[0].ID)
		require.NoError(t, err)
		// Two admins press the button at the same moment.
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Go(func() { _, errs[i] = p.RetryIngestFailure(ctx, stale, admin, noHook) })
		}
		wg.Wait()
		require.True(t, (errs[0] == nil) != (errs[1] == nil), "%v", errs)
		require.ErrorIs(t, errors.Join(errs...), ErrFailureNotOpen)
		require.Equal(t, "RESOLVED", failures(t, pool, tenant, ref)[0].Status)
	}
	require.Equal(t, 3, scan[int](t, pool, events, key))
	require.Equal(t, "2026-10-22 3.000000", scan[string](t, pool, `SELECT statement_date || ' ' || amount_usd FROM broker_statement_lines
		WHERE tenant_id = $1 AND ref = 'CB-9'`, tenant), "a retried clawback belongs to its statement")
	require.Equal(t, 2, scan[int](t, pool, `SELECT COUNT(*)::int FROM ingest_failures WHERE resolved_by = $1`, admin))
}

func TestPG_RefusedWebhookIsClosedAndIgnoredByContent(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	p := outboxProcessor(pool)
	send := func(eventID, data string) *Result {
		t.Helper()
		res, err := p.ProcessWebhook(ctx, tenant, &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: []entity.WebhookEvent{
			{EventID: eventID, EventType: entity.EventTradeClosed, Data: json.RawMessage(data)},
		}})
		require.NoError(t, err)
		return res
	}
	const line = `{"ticket":%s,"account_number":"1","symbol":"X","lots":"%s","close_time":"2026-10-10T09:00:00Z","rebate_amount":"8","rebate_currency":"USD"}`

	// The ticket was sent as a number; the corrected event closes the row.
	require.Equal(t, 1, send("e-1", fmt.Sprintf(line, "123", "1")).Rejected)
	require.Equal(t, 1, send("e-2", fmt.Sprintf(line, `"123"`, "1")).Accepted)
	require.Equal(t, "RESOLVED", failures(t, pool, tenant, "123")[0].Status)

	// Identical data without occurred_at stays ignored.
	bad := fmt.Sprintf(line, `"T-7"`, "0")
	send("e-3", bad)
	_, err := pool.Exec(ctx, `UPDATE ingest_failures SET status = 'IGNORED' WHERE tenant_id = $1 AND ref = 'T-7'`, tenant)
	require.NoError(t, err)
	send("e-3", bad)
	require.Len(t, failures(t, pool, tenant, "T-7"), 1)
}

func TestPG_RetriedClientWithoutTimeIsDatedByItsFirstRefusal(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	p := outboxProcessor(pool)
	created := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	id := uuid.New()
	_, err := pool.Exec(ctx, `INSERT INTO ingest_failures (id, tenant_id, source, kind, ref, payload, reason, created_at)
		VALUES ($1, $2, 'WEBHOOK', 'CLIENT', 'c-1', $3, 'x', $4)`, id, tenant,
		`{"event_id":"e","event_type":"CLIENT_UPSERT","occurred_at":"0001-01-01T00:00:00Z","data":{"client_id":"c-1","is_partner":true}}`, created)
	require.NoError(t, err)
	f, err := p.FindIngestFailure(ctx, id)
	require.NoError(t, err)
	_, err = p.RetryIngestFailure(ctx, f, addAdmin(t, pool), noHook)
	require.NoError(t, err)
	require.True(t, created.Equal(scan[time.Time](t, pool, `SELECT reported_at FROM broker_clients WHERE tenant_id = $1 AND external_client_id = 'c-1'`, tenant)))
}

// Statements, webhooks and retries that refuse and accept the same refs in opposite orders.
func TestPG_IngestTrackingDoesNotDeadlock(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	p := outboxProcessor(pool)
	admin := addAdmin(t, pool)
	const n = 40
	batch := func(offset int) (out []entity.TradeLine) {
		for i := range n {
			j := (i*offset + offset) % n
			tr := trade(fmt.Sprintf("D-%d", j), fmt.Sprint(j), "1", "USD")
			if (j+offset)%2 == 0 {
				tr.Lots = decimal.Zero
			}
			out = append(out, tr)
		}
		return out
	}
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for w := range 6 {
		wg.Go(func() {
			for round := range 6 {
				trades := batch([]int{1, n - 1, 3, 7}[(w+round)%4])
				var err error
				if w%2 == 0 {
					_, err = p.ProcessStatement(ctx, tenant, statement(trades, nil), entity.StatementSourcePull)
				} else {
					env := &entity.WebhookEnvelope{SchemaVersion: "1.0"}
					for _, tr := range trades {
						raw, _ := json.Marshal(tr)
						env.Events = append(env.Events, entity.WebhookEvent{EventID: tr.Ticket, EventType: entity.EventTradeClosed, Data: raw})
					}
					_, err = p.ProcessWebhook(ctx, tenant, env)
				}
				errs <- err
			}
		})
	}
	wg.Go(func() {
		for i := range 60 {
			var id uuid.UUID
			if pool.QueryRow(ctx, `SELECT id FROM ingest_failures WHERE tenant_id = $1 AND status = 'OPEN' OFFSET $2 LIMIT 1`, tenant, i%10).Scan(&id) != nil {
				continue
			}
			f, err := p.FindIngestFailure(ctx, id)
			if err == nil {
				_, err = p.RetryIngestFailure(ctx, f, admin, noHook)
			}
			if !errors.Is(err, ErrFailureNotOpen) {
				errs <- err
			}
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func TestPG_OldSchemaKeepsIngesting(t *testing.T) {
	dsn := os.Getenv("BROKER_PG_OLD_TEST_DSN")
	if dsn == "" {
		t.Skip("BROKER_PG_OLD_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	defer pool.Close()
	tenant := uuid.New()
	_, err = pool.Exec(ctx, `INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'T')`, tenant, tenant.String()[:8])
	require.NoError(t, err)
	p := outboxProcessor(pool)
	bad := trade("T-2", "1", "7", "USD")
	bad.Lots = decimal.Zero
	res, err := p.ProcessStatement(ctx, tenant, statement([]entity.TradeLine{trade("T-1", "1", "7", "USD"), bad}, nil), entity.StatementSourcePull)
	require.NoError(t, err)
	require.Equal(t, []int{1, 1}, []int{res.Accepted, res.Rejected})
	res, err = p.ProcessWebhook(ctx, tenant, &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: []entity.WebhookEvent{event(t, entity.EventTradeClosed, bad)}})
	require.NoError(t, err)
	require.Equal(t, 1, res.Rejected)
	_, err = p.FindIngestFailure(ctx, uuid.New())
	require.True(t, isInfra(err))
}
