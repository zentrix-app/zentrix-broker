package repository

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
)

const (
	// The locks of wallet-svc, exclusive: no trade, recall, settlement or tree change of the tenant runs meanwhile.
	queryPurgeLock = `SELECT pg_advisory_xact_lock(hashtextextended('broker-settlement:' || $1::uuid::text, 0)),
		pg_advisory_xact_lock(hashtext('wallet.tree'), hashtext($1::uuid::text))`

	queryPurgeAccounts = `
		SELECT id, account_number FROM trading_accounts
		WHERE tenant_id = $1 AND (account_number = $2 OR external_client_id = $3 OR tenant_user_id = $4)
		ORDER BY id FOR UPDATE`

	// A published trade reaches wallet-svc a moment later; one it refused never becomes a transaction, hence the time limit.
	queryPurgeProcessing = `
		SELECT EXISTS (
			SELECT 1 FROM (
				SELECT status, created_at, convert_from(payload, 'UTF8')::jsonb AS p FROM outbox_messages
				WHERE topic = 'broker.rebate-events' AND (status = 'PENDING' OR created_at > NOW() - INTERVAL '2 minutes')
			) o
			WHERE o.p ->> 'tenant_id' = $1::uuid::text
			  AND COALESCE(o.p #>> '{trade,account_number}', o.p #>> '{clawback,account_number}') = ANY($2::text[])
			  AND (o.status = 'PENDING' OR NOT EXISTS (
				SELECT 1 FROM transactions t WHERE t.tenant_id = $1
				AND t.external_transaction_id = COALESCE(o.p #>> '{trade,ticket}', o.p #>> '{clawback,clawback_id}')))
		)`

	queryPurgeReleased = `
		SELECT EXISTS (SELECT 1 FROM transactions t JOIN broker_settlements s ON s.id = t.settlement_id
		               WHERE t.id = ANY($1) AND s.status = 'RELEASED')
		    OR EXISTS (SELECT 1 FROM commission_transactions WHERE transaction_id = ANY($1) AND NOT held)`

	queryPurgeDownline = `
		SELECT EXISTS (SELECT 1 FROM tenant_users WHERE parent_tenant_user_id = $3)
		    OR EXISTS (SELECT 1 FROM broker_clients WHERE tenant_id = $1 AND parent_client_id = $2 AND external_client_id <> $2)`

	queryPurgeEarned = `
		SELECT EXISTS (SELECT 1 FROM commission_transactions WHERE beneficiary_tenant_user_id = $1 AND transaction_id <> ALL($2))
		    OR EXISTS (SELECT 1 FROM transactions WHERE (f0_tenant_user_id = $1 OR f1_tenant_user_id = $1 OR tenant_user_id = $1) AND id <> ALL($2))`

	queryPurgeWithdrawn = `
		SELECT EXISTS (SELECT 1 FROM withdrawals WHERE tenant_user_id = $1 AND status <> 'FAILED')
		    OR EXISTS (SELECT 1 FROM payout_transactions WHERE tenant_user_id = $1 AND status <> 'FAILED')`

	// Every writer locks wallets in member id order.
	queryPurgeLockWallets = `
		SELECT id FROM wallet_accounts
		WHERE tenant_id = $1 AND tenant_user_id IN (
			SELECT beneficiary_tenant_user_id FROM commission_transactions WHERE transaction_id = ANY($2) UNION SELECT $3::uuid)
		ORDER BY tenant_user_id, currency FOR UPDATE`

	// Takes the shares back out of the held balances and re-chains what is left of each ledger.
	queryPurgeLedger = `
		DELETE FROM wallet_ledgers l USING commission_transactions c
		WHERE c.transaction_id = ANY($1) AND l.reference_type = 'COMMISSION_TRANSACTION' AND l.reference_id = c.id`

	queryPurgeBalances = `
		UPDATE wallet_accounts w SET held_balance = held_balance - g.amount, row_version = row_version + 1, updated_at = NOW()
		FROM (
			SELECT l.wallet_account_id, SUM(l.held_after - l.held_before) AS amount
			FROM wallet_ledgers l JOIN commission_transactions c ON c.id = l.reference_id
			WHERE c.transaction_id = ANY($1) AND l.reference_type = 'COMMISSION_TRANSACTION'
			GROUP BY l.wallet_account_id
		) g
		WHERE w.id = g.wallet_account_id`

	queryPurgeRechain = `
		UPDATE wallet_ledgers l SET held_before = n.after - (l.held_after - l.held_before), held_after = n.after
		FROM (
			SELECT id, SUM(held_after - held_before) OVER (PARTITION BY wallet_account_id ORDER BY created_at, id) AS after
			FROM wallet_ledgers WHERE wallet_account_id = ANY($1)
		) n
		WHERE n.id = l.id AND l.held_after <> n.after`

	queryPurgeStatementLines = `
		DELETE FROM broker_statement_lines b USING transactions t
		WHERE t.id = ANY($1) AND b.tenant_id = t.tenant_id AND b.kind = t.type AND b.ref = t.external_transaction_id`

	// Nothing is pending by now. A published event left behind would look like a trade still on its way.
	queryPurgeEvents = `
		DELETE FROM outbox_messages o USING (
			SELECT id, convert_from(payload, 'UTF8')::jsonb AS p FROM outbox_messages WHERE topic = 'broker.rebate-events'
		) e
		WHERE e.id = o.id AND e.p ->> 'tenant_id' = $1::uuid::text
		  AND COALESCE(e.p #>> '{trade,account_number}', e.p #>> '{clawback,account_number}') = ANY($2::text[])`

	queryPurgeFailures = `
		DELETE FROM ingest_failures f WHERE f.tenant_id = $1 AND EXISTS (
			SELECT 1 FROM unnest($3::text[]) AS n(id)
			WHERE jsonb_path_exists(f.payload, $2::jsonpath, jsonb_build_object('id', n.id)))`
)

// What belongs to one member, children before parents.
var queriesPurgeMember = []string{
	`DELETE FROM payout_transactions WHERE tenant_user_id = $1`,
	`DELETE FROM withdrawals WHERE tenant_user_id = $1`,
	`DELETE FROM auto_withdraw_configs WHERE tenant_user_id = $1`,
	`DELETE FROM wallet_otps o USING user_wallets w WHERE w.id = o.user_wallet_id AND w.tenant_user_id = $1`,
	`DELETE FROM user_wallets WHERE tenant_user_id = $1`,
	`DELETE FROM wallet_adjustments WHERE tenant_user_id = $1`,
	`DELETE FROM wallet_ledgers l USING wallet_accounts w WHERE w.id = l.wallet_account_id AND w.tenant_user_id = $1`,
	`DELETE FROM wallet_accounts WHERE tenant_user_id = $1`,
	`DELETE FROM commission_agreements WHERE parent_tenant_user_id = $1 OR child_tenant_user_id = $1`,
	`DELETE FROM tree_history WHERE tenant_user_id = $1 OR parent_tenant_user_id = $1`,
	`DELETE FROM support_messages m USING support_tickets t WHERE t.id = m.ticket_id AND t.tenant_user_id = $1`,
	`DELETE FROM support_tickets WHERE tenant_user_id = $1`,
	`DELETE FROM kyc_profiles WHERE tenant_user_id = $1`,
	`DELETE FROM notification_preferences WHERE tenant_user_id = $1`,
	`DELETE FROM user_notifications WHERE tenant_user_id = $1`,
}

// PurgeRepository deletes test data of a broker across the shared database.
type PurgeRepository struct{ pool *pgxpool.Pool }

func NewPurgeRepository(pool *pgxpool.Pool) *PurgeRepository { return &PurgeRepository{pool: pool} }

// Purge deletes everything or, with an *entity.PurgeRefused, nothing. What Zentrix never heard of counts as deleted.
func (r *PurgeRepository) Purge(ctx context.Context, tenantID uuid.UUID, req brokerv1.PurgeRequest) (*entity.PurgeResult, error) {
	res := &entity.PurgeResult{}
	err := database.WithinTransaction(ctx, r.pool, func(ctx context.Context) error {
		p := purge{db: database.ResolveExecutor(ctx, r.pool, nil), tenant: tenantID, client: req.ClientID, number: req.AccountNumber}
		return p.run(ctx, res)
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

type purge struct {
	db             database.DBTX
	tenant         uuid.UUID
	client, number string

	member   *uuid.UUID // nil: the client never signed in, or only an account is reset
	userID   int64
	accounts []uuid.UUID
	numbers  []string
	trades   []uuid.UUID
}

func (p *purge) run(ctx context.Context, res *entity.PurgeResult) error {
	if err := p.exec(ctx, queryPurgeLock, p.tenant); err != nil {
		return err
	}
	if err := p.load(ctx); err != nil {
		return err
	}
	if err := p.check(ctx); err != nil {
		return err
	}
	if err := p.deleteTrades(ctx); err != nil {
		return err
	}
	res.Transactions = len(p.trades)
	if p.client == "" {
		return nil
	}
	res.ClientRemoved = true
	return p.deleteClient(ctx)
}

func (p *purge) load(ctx context.Context) error {
	if p.client != "" {
		var id uuid.UUID
		err := p.db.QueryRow(ctx, `SELECT id, user_id FROM tenant_users WHERE tenant_id = $1 AND external_user_uuid = $2 FOR UPDATE`, p.tenant, p.client).Scan(&id, &p.userID)
		if err == nil {
			p.member = &id
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	rows, err := p.db.Query(ctx, queryPurgeAccounts, p.tenant, textOrNull(p.number), textOrNull(p.client), p.member)
	if err != nil {
		return err
	}
	p.accounts, p.numbers = []uuid.UUID{}, []string{}
	var id uuid.UUID
	var number string
	if _, err = pgx.ForEachRow(rows, []any{&id, &number}, func() error {
		p.accounts, p.numbers = append(p.accounts, id), append(p.numbers, number)
		return nil
	}); err != nil {
		return err
	}
	p.trades, err = p.ids(ctx, `SELECT id FROM transactions WHERE trading_account_id = ANY($1) ORDER BY id FOR UPDATE`, p.accounts)
	return err
}

func (p *purge) check(ctx context.Context) error {
	type rule struct {
		code, reason, query string
		args                []any
	}
	rules := []rule{
		{brokerv1.PurgeProcessing, "trades are still being processed, try again in a moment", queryPurgeProcessing, []any{p.tenant, p.numbers}},
		{brokerv1.PurgeReleased, "commission of these trades was already released to the members", queryPurgeReleased, []any{p.trades}},
	}
	if p.client != "" {
		rules = append(rules, rule{brokerv1.PurgeHasDownline, "others still stand under this client", queryPurgeDownline, []any{p.tenant, p.client, p.member}})
	}
	if p.member != nil {
		rules = append(rules,
			rule{brokerv1.PurgeEarned, "the client has a share of trades of others", queryPurgeEarned, []any{p.member, p.trades}},
			rule{brokerv1.PurgeWithdrawn, "the client has withdrawals that were paid or are not finished", queryPurgeWithdrawn, []any{p.member}},
		)
	}
	for _, c := range rules {
		var refused bool
		if err := p.db.QueryRow(ctx, c.query, c.args...).Scan(&refused); err != nil {
			return err
		}
		if refused {
			return &entity.PurgeRefused{Code: c.code, Reason: c.reason}
		}
	}
	return nil
}

func (p *purge) deleteTrades(ctx context.Context) error {
	wallets, err := p.ids(ctx, queryPurgeLockWallets, p.tenant, p.trades, p.member)
	if err != nil {
		return err
	}
	for _, step := range []struct {
		query string
		arg   any
	}{
		{queryPurgeBalances, p.trades},
		{queryPurgeLedger, p.trades},
		{queryPurgeRechain, wallets},
		{queryPurgeStatementLines, p.trades},
		{`DELETE FROM commission_transactions WHERE transaction_id = ANY($1)`, p.trades},
		{`DELETE FROM transactions WHERE id = ANY($1)`, p.trades},
	} {
		if err := p.exec(ctx, step.query, step.arg); err != nil {
			return err
		}
	}
	if err := p.exec(ctx, queryPurgeEvents, p.tenant, p.numbers); err != nil {
		return err
	}
	return p.deleteFailures(ctx, "account_number", p.numbers)
}

func (p *purge) deleteClient(ctx context.Context) error {
	if err := p.exec(ctx, `DELETE FROM trading_accounts WHERE id = ANY($1)`, p.accounts); err != nil {
		return err
	}
	if p.member != nil {
		for _, query := range queriesPurgeMember {
			if err := p.exec(ctx, query, p.member); err != nil {
				return err
			}
		}
		if err := p.exec(ctx, `DELETE FROM tenant_users WHERE id = $1`, p.member); err != nil {
			return err
		}
		// The sign-in goes too, unless the person is a member of another broker.
		if err := p.exec(ctx, `
			WITH gone AS (DELETE FROM users u WHERE id = $1 AND NOT EXISTS (SELECT 1 FROM tenant_users WHERE user_id = u.id) RETURNING email)
			DELETE FROM email_logs l USING gone WHERE LOWER(l.recipient) = LOWER(gone.email)`, p.userID); err != nil {
			return err
		}
	}
	if err := p.exec(ctx, `DELETE FROM broker_clients WHERE tenant_id = $1 AND external_client_id = $2`, p.tenant, p.client); err != nil {
		return err
	}
	return p.deleteFailures(ctx, "client_id", []string{p.client})
}

// deleteFailures removes refused lines that name one of the ids in the given field.
func (p *purge) deleteFailures(ctx context.Context, field string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := p.exec(ctx, queryIngestLock, p.tenant); err != nil {
		return err
	}
	return p.exec(ctx, queryPurgeFailures, p.tenant, `$.**.`+field+` ? (@ == $id)`, ids)
}

func (p *purge) exec(ctx context.Context, query string, args ...any) error {
	_, err := p.db.Exec(ctx, query, args...)
	return err
}

func (p *purge) ids(ctx context.Context, query string, args ...any) ([]uuid.UUID, error) {
	rows, err := p.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if ids == nil {
		ids = []uuid.UUID{} // a nil slice becomes NULL, and "<> ALL(NULL)" is never true
	}
	return ids, err
}
