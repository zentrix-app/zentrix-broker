//go:build pgintegration

// Runs against a database migrated with migrations/000001_init.up.sql:
//
//	BROKER_PG_TEST_DSN=postgres://... go test -tags pgintegration -race ./internal/service/
package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/internal/repository"
	"github.com/zentrix-app/zentrix-broker/internal/testutil"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
)

func pgSetup(t *testing.T) (*Processor, *pgxpool.Pool, uuid.UUID, uuid.UUID) {
	dsn := os.Getenv("BROKER_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("BROKER_PG_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tenant := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'T')`, tenant, tenant.String()[:8]); err != nil {
		t.Fatal(err)
	}
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (email) VALUES ($1) RETURNING id`, tenant.String()+"@x").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	tu := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) VALUES ($1,$2,$3,'exn-hung','F1')`, tu, tenant, uid); err != nil {
		t.Fatal(err)
	}
	return NewProcessor(repository.NewStore(pool), testutil.NewMockPublisher(), nil), pool, tenant, tu
}

func TestPG_ConcurrentUpsertsOnPlaceholder(t *testing.T) {
	p, _, tenant, _ := pgSetup(t)
	ctx := context.Background()
	if _, err := p.IngestTrades(ctx, tenant, []entity.TradeLine{trade("T-1", "777", "5", "USD")}); err != nil {
		t.Fatal(err)
	}
	const n = 20
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = p.account(ctx, tenant, account(fmt.Sprintf("exn-%d", i), "777", "USD"))
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrAccountOwnerConflict) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("accepted %d, want 1", ok)
	}
}

func TestPG_ConcurrentFirstUpserts(t *testing.T) {
	p, _, tenant, _ := pgSetup(t)
	ctx := context.Background()
	const n = 20
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = p.account(ctx, tenant, account(fmt.Sprintf("exn-%d", i), "888", "USD"))
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrAccountOwnerConflict) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("accepted %d, want 1", ok)
	}
}

func TestPG_TradeClaimsNeverUndoArchive(t *testing.T) {
	p, pool, tenant, tu := pgSetup(t)
	ctx := context.Background()
	// Account reported before the member linked: owned by client, no tenant user yet.
	if _, err := pool.Exec(ctx, `UPDATE tenant_users SET external_user_uuid = 'pending' WHERE id = $1`, tu); err != nil {
		t.Fatal(err)
	}
	if err := p.account(ctx, tenant, account("exn-hung", "51234567", "USD")); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_users SET external_user_uuid = 'exn-hung' WHERE id = $1`, tu); err != nil {
		t.Fatal(err)
	}

	archived := account("exn-hung", "51234567", "USD")
	archived.Status = "ARCHIVED"
	var wg sync.WaitGroup
	errs := make(chan error, 41)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := p.IngestTrades(ctx, tenant, []entity.TradeLine{trade(fmt.Sprintf("T-%d", i), "51234567", "5", "USD")})
			errs <- err
		}(i)
		if i == 5 {
			wg.Add(1)
			go func() { defer wg.Done(); errs <- p.account(ctx, tenant, archived) }()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var status string
	var owner *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT status, tenant_user_id FROM trading_accounts WHERE tenant_id=$1 AND account_number='51234567'`, tenant).Scan(&status, &owner); err != nil {
		t.Fatal(err)
	}
	if status != "ARCHIVED" || owner == nil || *owner != tu {
		t.Fatalf("status=%s owner=%v", status, owner)
	}
}

func TestPG_StatementAndPartners(t *testing.T) {
	p, _, tenant, _ := pgSetup(t)
	ctx := context.Background()
	st := statement([]entity.TradeLine{trade("T-1", "1", "10", "USD")}, nil)
	st.Clients = []entity.ClientUpsert{{ClientID: "exn-hung", IsPartner: true, PartnerCode: "P1"}}
	if _, err := p.ProcessStatement(ctx, tenant, st, entity.StatementSourceUpload); err != nil {
		t.Fatal(err)
	}
	parts, err := p.ListPartners(ctx, tenant)
	if err != nil || len(parts) != 1 || parts[0].TenantUserID == nil {
		t.Fatalf("partners=%+v err=%v", parts, err)
	}
}

func TestPG_AccountLockAllowsFKInserts(t *testing.T) {
	p, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	if err := p.account(ctx, tenant, account("exn-hung", "51234567", "USD")); err != nil {
		t.Fatal(err)
	}
	err := p.store.WithinTransaction(ctx, func(ctx context.Context) error {
		acc, err := p.store.FindAccountForUpdate(ctx, tenant, "51234567")
		if err != nil {
			return err
		}
		// The lock a FK check on transactions.trading_account_id takes.
		_, err = pool.Exec(context.Background(), `SELECT 1 FROM trading_accounts WHERE id = $1 FOR KEY SHARE NOWAIT`, acc.ID)
		return err
	})
	if err != nil {
		t.Fatalf("account lock blocks FK inserts: %v", err)
	}
}

func TestPG_StatementHistory(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	store := repository.NewStore(pool)

	today := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	earliest, done, err := store.StatementHistory(ctx, tenant, "2026-10-01", today)
	if err != nil || earliest != "" || len(done) != 0 {
		t.Fatalf("empty history: %q %v %v", earliest, done, err)
	}
	for _, rec := range []entity.StatementRecord{
		{StatementDate: "2026-09-20", Status: entity.StatementFailed},
		{StatementDate: "2026-10-02", Status: entity.StatementProcessed},
		{StatementDate: "2026-10-03", Status: entity.StatementPartial, ReceivedAt: today.Add(time.Hour)},
		{StatementDate: "2026-10-04", Status: entity.StatementFailed},
		{StatementDate: "2026-10-05", Status: entity.StatementPartial, ReceivedAt: today.Add(-time.Hour)},
		{StatementDate: "2026-10-06", Status: entity.StatementPartial, ReceivedAt: today.Add(-time.Hour)},
		{StatementDate: "2026-10-06", Status: entity.StatementFailed, ReceivedAt: today.Add(time.Hour)},
		{StatementDate: "2026-10-07", Status: entity.StatementProcessed, ReceivedAt: today.Add(-48 * time.Hour)},
		{StatementDate: "2026-10-07", Status: entity.StatementPartial, ReceivedAt: today.Add(-24 * time.Hour)},
	} {
		rec.TenantID, rec.Source = tenant, entity.StatementSourcePull
		if err := store.RecordStatement(ctx, &rec); err != nil {
			t.Fatal(err)
		}
	}
	earliest, done, err = store.StatementHistory(ctx, tenant, "2026-10-01", today)
	if err != nil {
		t.Fatal(err)
	}
	// 10-04 has no data yet and 10-05 was partial yesterday: both are pulled. 10-06 already had today's retry.
	if earliest != "2026-09-20" || len(done) != 4 || !done["2026-10-02"] || !done["2026-10-03"] || !done["2026-10-06"] || !done["2026-10-07"] {
		t.Fatalf("earliest %q done %v", earliest, done)
	}
}

func TestPG_FailedCommitHookRollsBackTheBatch(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	p := NewProcessor(repository.NewStore(pool), nil, nil, WithOutbox(database.NewOutboxRepository(pool)))
	lines := []entity.TradeLine{trade("T-1", "1", "10", "USD")}
	events := func() (n int) {
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_messages WHERE topic = 'broker.rebate-events' AND convert_from(payload, 'UTF8')::jsonb->>'tenant_id' = $1`, tenant.String()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	fail := func(context.Context, *entity.StatementRecord, *Result) error { return errors.New("audit failed") }
	if _, err := p.ProcessStatement(ctx, tenant, statement(lines, nil), entity.StatementSourceUpload, fail); err == nil {
		t.Fatal("hook error must fail the statement")
	}
	if _, err := p.IngestTrades(ctx, tenant, lines, fail); err == nil {
		t.Fatal("hook error must fail the csv batch")
	}
	if n := events(); n != 0 {
		t.Fatalf("%d events survived a failed audit", n)
	}
	if _, err := p.ProcessStatement(ctx, tenant, statement(lines, nil), entity.StatementSourceUpload); err != nil {
		t.Fatal(err)
	}
	if n := events(); n != 1 {
		t.Fatalf("events %d, want 1", n)
	}
}

func bindings(t *testing.T, pool *pgxpool.Pool, tenant uuid.UUID) (n int) {
	t.Helper()
	err := pool.QueryRow(context.Background(), `SELECT (SELECT COUNT(*) FROM trading_accounts WHERE tenant_id = $1)
		+ (SELECT COUNT(*) FROM broker_clients WHERE tenant_id = $1)`, tenant).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func outboxProcessor(pool *pgxpool.Pool) *Processor {
	return NewProcessor(repository.NewStore(pool), nil, nil, WithOutbox(database.NewOutboxRepository(pool)))
}

func TestPG_FailedStatementLeavesNoBindings(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx := context.Background()
	p := outboxProcessor(pool)
	st := statement([]entity.TradeLine{trade("T-1", "900", "10", "USD")}, nil)
	st.Clients = []entity.ClientUpsert{{ClientID: "attacker", IsPartner: true}}
	st.Accounts = []entity.AccountUpsert{account("attacker", "901", "USD")}
	st.StatementDate = "0000-01-01"
	if _, err := p.ProcessStatement(ctx, tenant, st, entity.StatementSourceUpload); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("got %v", err)
	}
	if n := bindings(t, pool, tenant); n != 0 {
		t.Fatalf("%d rows survived the exploit", n)
	}

	// The same outcome when the date passes validation and PostgreSQL fails the last write itself.
	st.StatementDate = "2026-10-22"
	ctxCancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	badSQL := func(txCtx context.Context, _ *entity.StatementRecord, _ *Result) error {
		_, err := database.TxFromContext(txCtx).Exec(txCtx, `SELECT '0000-01-01'::date`)
		cancel() // the caller hanging up must not lose the FAILED row
		return err
	}
	if _, err := p.ProcessStatement(ctxCancelled, tenant, st, entity.StatementSourceUpload, badSQL); !isInfra(err) {
		t.Fatalf("got %v", err)
	}
	if n := bindings(t, pool, tenant); n != 0 {
		t.Fatalf("%d rows survived a failed final write", n)
	}
	var failed int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM broker_statements WHERE tenant_id = $1 AND status = 'FAILED' AND lines_accepted = 0`, tenant).Scan(&failed); err != nil || failed != 1 {
		t.Fatalf("FAILED rows %d, %v", failed, err)
	}

	if _, err := p.IngestTrades(ctx, tenant, st.Trades, func(context.Context, *entity.StatementRecord, *Result) error { return errors.New("audit failed") }); err == nil {
		t.Fatal("csv must fail with its hook")
	}
	if n := bindings(t, pool, tenant); n != 0 {
		t.Fatalf("%d rows survived a failed csv", n)
	}
}

func TestPG_RejectedLinesDoNotAbortTheBatch(t *testing.T) {
	_, pool, tenant, tu := pgSetup(t)
	ctx := context.Background()
	p := outboxProcessor(pool)
	if err := p.account(ctx, tenant, account("other", "500", "USD")); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("9", 51)
	st := statement([]entity.TradeLine{
		trade("T-1", "501", "10", "USD"), trade("T-2", "501", "10", "USC"), trade("T-3", long, "1", "USD"), trade("T-4", "502", "1", "USD"),
	}, []entity.ClawbackLine{
		{OriginalTicket: "T-1", AccountNumber: "501", Amount: decimal.NewFromInt(1), Currency: "USD", Reason: "OTHER"},
		{OriginalTicket: "T-9", AccountNumber: "nobody", Amount: decimal.NewFromInt(1), Currency: "USD", Reason: "OTHER"},
	})
	st.Clients = []entity.ClientUpsert{{ClientID: "z"}, {ClientID: "nul\x00"}, {ClientID: strings.Repeat("c", 101)}, {ClientID: "a"}}
	st.Accounts = []entity.AccountUpsert{account("exn-hung", "501", "USD"), account("exn-hung", "500", "USD"), account("exn-hung", long, "USD")}
	res, err := p.ProcessStatement(ctx, tenant, st, entity.StatementSourcePull)
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 6 || res.Rejected != 7 {
		t.Fatalf("result %+v", res)
	}
	if len(res.Bindings) != 1 || res.Bindings[0] != (AccountBinding{AccountNumber: "501", ClientID: "exn-hung"}) {
		t.Fatalf("bindings %+v", res.Bindings)
	}
	var owner *uuid.UUID
	var events int
	if err := pool.QueryRow(ctx, `SELECT tenant_user_id, (SELECT COUNT(*) FROM outbox_messages WHERE key LIKE $2)
		FROM trading_accounts WHERE tenant_id = $1 AND account_number = '501'`, tenant, tenant.String()+":%").Scan(&owner, &events); err != nil {
		t.Fatal(err)
	}
	if owner == nil || *owner != tu || events != 3 {
		t.Fatalf("owner %v, events %d", owner, events)
	}
}

// Opposite line orders deadlock unless every batch takes its locks in one global order.
func TestPG_ConcurrentBatchesAndWebhooksDoNotDeadlock(t *testing.T) {
	_, pool, tenant, _ := pgSetup(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	p := outboxProcessor(pool)
	const accounts, rounds = 60, 8
	for round := range rounds {
		var forward []int
		for i := range accounts {
			forward = append(forward, i)
		}
		backward := slices.Clone(forward)
		slices.Reverse(backward)
		number := func(i int) string { return fmt.Sprintf("%d-%d", round, i) }
		client := func(i int) string { return fmt.Sprintf("c-%d-%d", round, i) }

		// Half of the accounts already exist, so both the insert and the lock path are contended.
		for i := 0; i < accounts; i += 2 {
			if err := p.account(ctx, tenant, account(client(i), number(i), "USD")); err != nil {
				t.Fatal(err)
			}
		}
		lines := func(order []int, tag string) (cs []entity.ClientUpsert, as []entity.AccountUpsert, ts []entity.TradeLine) {
			for _, i := range order {
				cs = append(cs, entity.ClientUpsert{ClientID: client(i)})
				as = append(as, account(client(i), number(i), "USD"))
				ts = append(ts, trade(fmt.Sprintf("%s-%d", tag, i), number(i), "1", "USD"))
			}
			return cs, as, ts
		}
		var jobs []func() error
		for n, order := range [][]int{forward, backward, forward, backward} {
			cs, as, ts := lines(order, fmt.Sprintf("s%d", n))
			jobs = append(jobs, func() error {
				st := statement(ts, nil)
				st.Clients, st.Accounts = cs, as
				_, err := p.ProcessStatement(ctx, tenant, st, entity.StatementSourceUpload)
				return err
			}, func() error {
				_, err := p.IngestTrades(ctx, tenant, ts)
				return err
			}, func() error {
				env := &entity.WebhookEnvelope{SchemaVersion: "1.0"}
				for i := range cs {
					env.Events = append(env.Events, event(t, entity.EventAccountUpsert, as[i]), event(t, entity.EventClientUpsert, cs[i]),
						event(t, entity.EventTradeClosed, ts[i]))
				}
				res, err := p.ProcessWebhook(ctx, tenant, env)
				if err == nil && res.Rejected > 0 {
					err = fmt.Errorf("rejected %+v", res.Errors)
				}
				return err
			})
		}
		errs := make([]error, len(jobs))
		var wg sync.WaitGroup
		for i, job := range jobs {
			wg.Go(func() { errs[i] = job() })
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}
