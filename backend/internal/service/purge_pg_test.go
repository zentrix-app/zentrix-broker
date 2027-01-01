//go:build pgintegration

package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/internal/repository"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

// purgeHarness has the branch minh (F0) > lan (F1) > hung and mai (F2), each with one account.
type purgeHarness struct {
	t       *testing.T
	pool    *pgxpool.Pool
	tenant  uuid.UUID
	member  map[string]uuid.UUID
	account map[string]uuid.UUID
	wallet  map[string]uuid.UUID
}

func newPurgeHarness(t *testing.T) *purgeHarness {
	_, pool, tenant, _ := pgSetup(t)
	h := &purgeHarness{t, pool, tenant, map[string]uuid.UUID{}, map[string]uuid.UUID{}, map[string]uuid.UUID{}}
	for _, m := range [][3]string{{"minh", "F0", ""}, {"lan", "F1", "minh"}, {"hung", "F2", "lan"}, {"mai", "F2", "lan"}} {
		name, parent := m[0], any(nil)
		if m[2] != "" {
			parent = h.member[m[2]]
		}
		h.member[name], h.account[name], h.wallet[name] = uuid.New(), uuid.New(), uuid.New()
		uid := scan[int64](t, pool, `INSERT INTO users (email) VALUES ($1) RETURNING id`, name+h.tenant.String()+"@x")
		h.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, parent_tenant_user_id) VALUES ($1,$2,$3,$4,$5,$6)`, h.member[name], tenant, uid, name, m[1], parent)
		h.exec(`INSERT INTO broker_clients (tenant_id, external_client_id, reported_at, tier, parent_client_id) VALUES ($1,$2,NOW(),$3,NULLIF($4,''))`, tenant, name, m[1], m[2])
		h.exec(`INSERT INTO trading_accounts (id, tenant_id, tenant_user_id, external_client_id, account_number) VALUES ($1,$2,$3,$4,$5)`, h.account[name], tenant, h.member[name], name, "acc-"+name)
		h.exec(`INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id) VALUES ($1,$2,$3)`, h.wallet[name], tenant, h.member[name])
	}
	return h
}

func (h *purgeHarness) exec(sql string, args ...any) {
	h.t.Helper()
	_, err := h.pool.Exec(context.Background(), sql, args...)
	require.NoError(h.t, err)
}

// trade books a closed trade the way wallet-svc does: 30 to minh, 42 to lan, 28 to the trader, all held.
func (h *purgeHarness) trade(trader, ticket string) uuid.UUID {
	h.t.Helper()
	id := uuid.New()
	h.exec(`INSERT INTO transactions (id, tenant_id, tenant_user_id, trading_account_id, external_transaction_id, symbol, close_time, rebate_amount, rebate_usd, status, f0_tenant_user_id, f1_tenant_user_id)
		VALUES ($1,$2,$3,$4,$5,'XAUUSD',NOW(),100,100,'PROCESSED',$6,$7)`, id, h.tenant, h.member[trader], h.account[trader], ticket, h.member["minh"], h.member["lan"])
	h.exec(`INSERT INTO broker_statement_lines (tenant_id, kind, ref, statement_date, amount_usd) VALUES ($1,'TRADE',$2,'2026-10-20',100)`, h.tenant, ticket)
	for _, s := range []struct {
		name, role string
		amount     int
	}{{"minh", "F0", 30}, {"lan", "F1", 42}, {trader, "F2", 28}} {
		comm := uuid.New()
		h.exec(`INSERT INTO commission_transactions (id, tenant_id, transaction_id, beneficiary_tenant_user_id, role, base_amount, commission_amount, held) VALUES ($1,$2,$3,$4,$5,100,$6,TRUE)`, comm, h.tenant, id, h.member[s.name], s.role, s.amount)
		h.exec(`WITH w AS (UPDATE wallet_accounts SET held_balance = held_balance + $3 WHERE id = $1 RETURNING held_balance)
			INSERT INTO wallet_ledgers (tenant_id, wallet_account_id, type, amount, available_before, available_after, pending_before, pending_after, held_before, held_after, reference_type, reference_id, created_at)
			SELECT $2, $1, 'COMMISSION', $3, 0, 0, 0, 0, held_balance - $3, held_balance, 'COMMISSION_TRANSACTION', $4, clock_timestamp() FROM w`, h.wallet[s.name], h.tenant, s.amount, comm)
	}
	return id
}

// published leaves the outbox row of a trade that wallet-svc has booked.
func (h *purgeHarness) published(account, ticket string) {
	h.t.Helper()
	h.exec(`INSERT INTO outbox_messages (service, topic, key, status, payload) VALUES ('broker','broker.rebate-events','k','PUBLISHED',convert_to(jsonb_build_object('tenant_id',$1::text,'trade',jsonb_build_object('account_number',$2::text,'ticket',$3::text))::text,'UTF8'))`, h.tenant.String(), account, ticket)
}

func (h *purgeHarness) held(name string) int {
	return scan[int](h.t, h.pool, `SELECT held_balance::int FROM wallet_accounts WHERE id = $1`, h.wallet[name])
}

func (h *purgeHarness) count(sql string, args ...any) int {
	h.t.Helper()
	return scan[int](h.t, h.pool, `SELECT COUNT(*)::int FROM `+sql, args...)
}

// requireChained checks that the rows of every ledger follow each other up to the balance.
func (h *purgeHarness) requireChained() {
	h.t.Helper()
	require.Zero(h.t, h.count(`(SELECT held_before, LAG(held_after, 1, 0) OVER (PARTITION BY wallet_account_id ORDER BY created_at, id) AS prev
		FROM wallet_ledgers WHERE tenant_id = $1) l WHERE held_before <> prev`, h.tenant))
	require.Zero(h.t, h.count(`wallet_accounts w WHERE tenant_id = $1 AND held_balance <>
		(SELECT COALESCE(SUM(held_after - held_before), 0) FROM wallet_ledgers WHERE wallet_account_id = w.id)`, h.tenant))
}

func (h *purgeHarness) purge(client, account string) (*entity.PurgeResult, error) {
	return repository.NewPurgeRepository(h.pool).Purge(context.Background(), h.tenant,
		brokerv1.PurgeRequest{SchemaVersion: brokerv1.SchemaVersion, ClientID: client, AccountNumber: account})
}

func (h *purgeHarness) refused(code, client, account string) {
	h.t.Helper()
	_, err := h.purge(client, account)
	var refused *entity.PurgeRefused
	require.ErrorAs(h.t, err, &refused)
	require.Equal(h.t, code, refused.Code)
}

func TestPG_PurgeResetsOneAccount(t *testing.T) {
	h := newPurgeHarness(t)
	h.trade("hung", "1")
	h.trade("mai", "2")
	h.trade("hung", "3")
	h.trade("mai", "4")
	h.published("acc-hung", "1")

	res, err := h.purge("", "acc-hung")
	require.NoError(t, err)
	require.Equal(t, &entity.PurgeResult{Transactions: 2}, res)
	require.Equal(t, []int{60, 84, 0, 56}, []int{h.held("minh"), h.held("lan"), h.held("hung"), h.held("mai")})
	h.requireChained()
	require.Equal(t, 2, h.count(`transactions WHERE tenant_id = $1`, h.tenant))
	require.Equal(t, 2, h.count(`broker_statement_lines WHERE tenant_id = $1`, h.tenant))
	require.Equal(t, 1, h.count(`trading_accounts WHERE id = $1`, h.account["hung"]))
	require.Equal(t, 1, h.count(`tenant_users WHERE id = $1`, h.member["hung"]))

	res, err = h.purge("", "acc-hung")
	require.NoError(t, err, "again is harmless, also right after the trades were published")
	require.Zero(t, res.Transactions)
}

func TestPG_PurgeDeletesAClient(t *testing.T) {
	h := newPurgeHarness(t)
	trade := h.trade("hung", "1")
	h.trade("mai", "2")
	hung := h.member["hung"]
	// A recall, as wallet-svc books it: its own transaction and a negative share that reverses the first.
	h.exec(`INSERT INTO transactions (tenant_id, tenant_user_id, trading_account_id, external_transaction_id, type, original_transaction_id, symbol, close_time, rebate_amount, rebate_usd, status)
		VALUES ($1,$2,$3,'cb-1','CLAWBACK',$4,'XAUUSD',NOW(),-10,-10,'PROCESSED')`, h.tenant, hung, h.account["hung"], trade)
	wallet := uuid.New()
	h.exec(`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address) VALUES ($1,$2,$3,'0x1')`, wallet, h.tenant, hung)
	h.exec(`INSERT INTO wallet_otps (user_wallet_id, otp_hash, expires_at) VALUES ($1,'x',NOW())`, wallet)
	h.exec(`INSERT INTO withdrawals (tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, receive_amount, wallet_address, status, idempotency_key) VALUES ($1,$2,$3,$4,10,9.8,'0x1','FAILED','k')`, h.tenant, hung, h.wallet["hung"], wallet)
	h.exec(`INSERT INTO kyc_profiles (tenant_user_id, tenant_id, status, full_name_enc, birth_date_enc, country, id_type, id_number_enc) VALUES ($1,$2,'PENDING','x','x','VN','PASSPORT','x')`, hung, h.tenant)
	h.exec(`INSERT INTO ingest_failures (tenant_id, source, kind, ref, payload, reason) VALUES ($1,'WEBHOOK','TRADE','9','{"data":{"account_number":"acc-hung"}}','x'), ($1,'WEBHOOK','TRADE','8','{"data":{"account_number":"acc-mai"}}','x')`, h.tenant)

	res, err := h.purge("hung", "")
	require.NoError(t, err)
	require.Equal(t, &entity.PurgeResult{Transactions: 2, ClientRemoved: true}, res)
	require.Equal(t, []int{30, 42, 28}, []int{h.held("minh"), h.held("lan"), h.held("mai")})
	h.requireChained()
	require.Zero(t, h.count(`tenant_users WHERE id = $1`, hung))
	require.Zero(t, h.count(`users WHERE email = $1`, "hung"+h.tenant.String()+"@x"))
	require.Zero(t, h.count(`broker_clients WHERE tenant_id = $1 AND external_client_id = 'hung'`, h.tenant))
	require.Zero(t, h.count(`trading_accounts WHERE id = $1`, h.account["hung"]))
	require.Equal(t, 1, h.count(`ingest_failures WHERE tenant_id = $1`, h.tenant))

	res, err = h.purge("hung", "")
	require.NoError(t, err)
	require.Zero(t, res.Transactions)
}

func TestPG_PurgeBottomUpClearsTheBranch(t *testing.T) {
	h := newPurgeHarness(t)
	h.trade("hung", "1")
	h.trade("mai", "2")
	h.refused(brokerv1.PurgeHasDownline, "minh", "")
	for _, client := range []string{"hung", "mai", "lan", "minh"} {
		_, err := h.purge(client, "")
		require.NoError(t, err, client)
	}
	require.Zero(t, h.count(`wallet_ledgers WHERE tenant_id = $1`, h.tenant))
	require.Zero(t, h.count(`transactions WHERE tenant_id = $1`, h.tenant))
}

func TestPG_PurgeRefusesWhatWouldLoseMoney(t *testing.T) {
	t.Run("share of others", func(t *testing.T) {
		h := newPurgeHarness(t)
		h.trade("hung", "1")
		h.exec(`UPDATE tenant_users SET parent_tenant_user_id = $2 WHERE parent_tenant_user_id = $1`, h.member["lan"], h.member["minh"])
		h.exec(`UPDATE broker_clients SET parent_client_id = 'minh' WHERE tenant_id = $1 AND parent_client_id = 'lan'`, h.tenant)
		h.refused(brokerv1.PurgeEarned, "lan", "")
	})
	t.Run("released", func(t *testing.T) {
		h := newPurgeHarness(t)
		trade, settlement := h.trade("hung", "1"), uuid.New()
		h.exec(`INSERT INTO broker_settlements (id, tenant_id, cutoff, status, released_at, created_by) VALUES ($1,$2,NOW(),'RELEASED',NOW(),$3)`, settlement, h.tenant, addAdmin(t, h.pool))
		h.exec(`UPDATE transactions SET settlement_id = $2 WHERE id = $1`, trade, settlement)
		h.refused(brokerv1.PurgeReleased, "", "acc-hung")
		h.refused(brokerv1.PurgeReleased, "hung", "")
		require.Equal(t, 28, h.held("hung"))
	})
	t.Run("withdrawn", func(t *testing.T) {
		h := newPurgeHarness(t)
		wallet := uuid.New()
		h.exec(`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address) VALUES ($1,$2,$3,'0x1')`, wallet, h.tenant, h.member["hung"])
		h.exec(`INSERT INTO withdrawals (tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, receive_amount, wallet_address, status, idempotency_key) VALUES ($1,$2,$3,$4,10,9.8,'0x1','CONFIRMED','k')`, h.tenant, h.member["hung"], h.wallet["hung"], wallet)
		h.refused(brokerv1.PurgeWithdrawn, "hung", "")
	})
	t.Run("on the way", func(t *testing.T) {
		h := newPurgeHarness(t)
		h.exec(`INSERT INTO outbox_messages (service, topic, key, payload) VALUES ('broker','broker.rebate-events','k',convert_to(jsonb_build_object('tenant_id',$1::text,'trade',jsonb_build_object('account_number','acc-hung','ticket','5'))::text,'UTF8'))`, h.tenant.String())
		h.refused(brokerv1.PurgeProcessing, "", "acc-hung")
		_, err := h.purge("", "acc-mai")
		require.NoError(t, err)
	})
}

func TestPG_PurgeStaysInsideItsBroker(t *testing.T) {
	mine, other := newPurgeHarness(t), newPurgeHarness(t)
	other.trade("hung", "1")
	_, err := mine.purge("hung", "")
	require.NoError(t, err)
	require.Equal(t, 1, other.count(`transactions WHERE tenant_id = $1`, other.tenant))
	require.Equal(t, 1, other.count(`tenant_users WHERE id = $1`, other.member["hung"]))
}
