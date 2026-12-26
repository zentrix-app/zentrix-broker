//go:build pgintegration

// End-to-end tests of the real module against databases migrated by zentrix-backend-go/cmd/migrate:
//
//	BROKER_PG_TEST_DSN      every migration applied
//	BROKER_PG_OLD_TEST_DSN  migrations up to 000005 only
package module

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-broker/internal/repository"
	"github.com/zentrix-app/zentrix-broker/pkg/core/app"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
	"github.com/zentrix-app/zentrix-broker/pkg/core/security"
	"github.com/zentrix-app/zentrix-broker/pkg/core/security/jwttest"
)

const envSecret = "env-webhook-secret-0123456789abcdef0123"

type harness struct {
	t      *testing.T
	e      *echo.Echo
	pool   *pgxpool.Pool
	cipher *security.Cipher
	keys   *jwttest.Pair
}

type tenant struct {
	id   uuid.UUID
	code string
}

func openPool(t *testing.T, env string) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skip(env + " not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return pool
}

func addTenant(t *testing.T, pool *pgxpool.Pool) tenant {
	t.Helper()
	tn := tenant{id: uuid.New()}
	tn.code = "t-" + tn.id.String()[:8]
	_, err := pool.Exec(context.Background(), `INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'T')`, tn.id, tn.code)
	require.NoError(t, err)
	return tn
}

// start runs the module the way cmd/server does, with env listing the given tenants.
func start(t *testing.T, pool *pgxpool.Pool, withKey bool, envTenants ...tenant) *harness {
	t.Helper()
	keys := jwttest.NewPair(t)
	key := bytes.Repeat([]byte{9}, 32)
	cipher, err := security.NewCipher(key)
	require.NoError(t, err)

	secrets := ""
	for _, tn := range envTenants {
		secrets += fmt.Sprintf("%s:%s:%s,", tn.code, tn.id, envSecret)
	}
	for k, v := range map[string]string{
		"AUTH_JWT_PUBLIC_KEY": keys.PublicKeyPEM, "BROKER_WEBHOOK_SECRETS": secrets, "BROKER_CONNECTIONS_REFRESH": "1s",
		"BROKER_WEBHOOK_SECRET": "", "BROKER_STATEMENT_SOURCES": os.Getenv("TEST_STATEMENT_SOURCES"), "BROKER_STATEMENT_URL": "", "BROKER_STATEMENT_PULL_HOUR_UTC": "0",
		"DATA_ENCRYPTION_KEY": "",
	} {
		t.Setenv(k, v)
	}
	if withKey {
		t.Setenv("DATA_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(key))
	}

	m, err := New(WithDatabase(pool))
	require.NoError(t, err)
	e := app.NewServer(app.Config{Logger: m.log})
	m.Mount(e)
	require.NoError(t, m.Start(context.Background()))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, m.Stop(ctx))
	})
	return &harness{t: t, e: e, pool: pool, cipher: cipher, keys: keys}
}

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	_, err := h.pool.Exec(context.Background(), sql, args...)
	require.NoError(h.t, err)
}

func (h *harness) seal(aad, value string) string {
	h.t.Helper()
	enc, err := h.cipher.EncryptWithAAD([]byte(value), []byte(aad))
	require.NoError(h.t, err)
	return enc
}

func (h *harness) connect(tn tenant, secret string) {
	h.t.Helper()
	h.exec(`INSERT INTO broker_connections (tenant_id, webhook_secret_enc) VALUES ($1, $2)
		ON CONFLICT (tenant_id) DO UPDATE SET webhook_secret_enc = EXCLUDED.webhook_secret_enc`,
		tn.id, h.seal("broker.webhook_secret:"+tn.id.String(), secret))
}

func (h *harness) do(req *http.Request) int {
	rec := httptest.NewRecorder()
	h.e.ServeHTTP(rec, req)
	return rec.Code
}

func (h *harness) webhook(code, secret string) int {
	body := []byte(`{"schema_version":"1.0","events":[{"event_id":"e1","event_type":"CLIENT_UPSERT","occurred_at":"2026-10-10T09:00:05Z","data":{"client_id":"c1","is_partner":true}}]}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/brokers/webhooks/"+code, bytes.NewReader(body))
	req.Header.Set(brokerv1.HeaderTimestamp, ts)
	req.Header.Set(brokerv1.HeaderSignature, brokerv1.Sign([]byte(secret), ts, body))
	return h.do(req)
}

func (h *harness) eventually(want int, fn func() int, msg string) {
	h.t.Helper()
	require.Eventually(h.t, func() bool { return fn() == want }, 5*time.Second, 50*time.Millisecond, msg)
}

func (h *harness) admin(method, path string, body []byte, contentType string, id uuid.UUID) int {
	h.t.Helper()
	tok, err := h.keys.Signer.GenerateAdminAccessToken(id.String(), "OPERATOR")
	require.NoError(h.t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", contentType)
	return h.do(req)
}

func (h *harness) addAdmin(role string, scope ...tenant) uuid.UUID {
	h.t.Helper()
	id := uuid.New()
	h.exec(`INSERT INTO admins (id, email, password_hash, role) VALUES ($1, $2, 'x', $3)`, id, id.String()+"@x", role)
	for _, tn := range scope {
		h.exec(`INSERT INTO admin_tenant_scopes (admin_id, tenant_id) VALUES ($1, $2)`, id, tn.id)
	}
	return id
}

func (h *harness) count(sql string, args ...any) (n int) {
	h.t.Helper()
	require.NoError(h.t, h.pool.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

var statementJSON = []byte(`{"schema_version":"1.0","statement_date":"2026-10-22","clients":[],"accounts":[],
	"trades":[{"ticket":"T-1","account_number":"1","symbol":"EURUSD","lots":"1","close_time":"2026-10-22T10:00:00Z","rebate_amount":"8","rebate_currency":"USD"}],
	"clawbacks":[],"totals":{"trade_count":1,"clawback_count":0,"rebate_total_usd":"8","clawback_total_usd":"0"}}`)

// csvForm builds the multipart body of the CSV upload.
func csvForm(t *testing.T, tn tenant) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	require.NoError(t, w.WriteField("tenant_id", tn.id.String()))
	f, err := w.CreateFormFile("file", "trades.csv")
	require.NoError(t, err)
	_, _ = f.Write([]byte("account,ticket,symbol,lots,close_time,rebate\n1,C-1,EURUSD,1.00,2026-10-22T10:00:00Z,5.00\n"))
	require.NoError(t, w.Close())
	return buf.Bytes(), w.FormDataContentType()
}

func TestPG_BrokerLifecycleWithoutRestart(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	envTenant := addTenant(t, pool)
	h := start(t, pool, true, envTenant)
	const s1, s2 = "runtime-secret-one-0123456789abcdef", "runtime-secret-two-0123456789abcdef"

	added := addTenant(t, pool)
	require.Equal(t, 401, h.webhook(added.code, s1))
	h.connect(added, s1)
	h.eventually(200, func() int { return h.webhook(added.code, s1) }, "added broker accepted after refresh")
	require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM broker_clients WHERE tenant_id = $1`, added.id))
	require.Equal(t, 401, h.webhook(added.code, s2), "wrong signature")
	require.Equal(t, 401, h.webhook(added.code, envSecret), "another broker's secret")

	h.connect(added, s2)
	h.eventually(401, func() int { return h.webhook(added.code, s1) }, "old secret refused after rotation")
	require.Equal(t, 200, h.webhook(added.code, s2))

	h.exec(`UPDATE broker_connections SET enabled = FALSE WHERE tenant_id = $1`, added.id)
	h.eventually(401, func() int { return h.webhook(added.code, s2) }, "disabled row")
	h.exec(`UPDATE broker_connections SET enabled = TRUE WHERE tenant_id = $1`, added.id)
	h.eventually(200, func() int { return h.webhook(added.code, s2) }, "enabled again")
	h.exec(`UPDATE tenants SET status = 'SUSPENDED' WHERE id = $1`, added.id)
	h.eventually(401, func() int { return h.webhook(added.code, s2) }, "suspended tenant")
	h.exec(`UPDATE tenants SET status = 'ACTIVE' WHERE id = $1`, added.id)
	h.eventually(200, func() int { return h.webhook(added.code, s2) }, "active again")

	h.exec(`UPDATE broker_connections SET webhook_secret_enc = 'v1:broken' WHERE tenant_id = $1`, added.id)
	h.eventually(401, func() int { return h.webhook(added.code, s2) }, "unreadable row")
	require.Equal(t, 200, h.webhook(envTenant.code, envSecret), "one bad row must not affect others")

	h.exec(`UPDATE tenants SET status = 'DISABLED' WHERE id = $1`, envTenant.id)
	h.eventually(401, func() int { return h.webhook(envTenant.code, envSecret) }, "env broker of a disabled tenant")
	h.exec(`UPDATE tenants SET status = 'ACTIVE' WHERE id = $1`, envTenant.id)
	h.eventually(200, func() int { return h.webhook(envTenant.code, envSecret) }, "env broker back")

	h.connect(envTenant, s1)
	h.eventually(200, func() int { return h.webhook(envTenant.code, s1) }, "row wins over env")
	require.Equal(t, 401, h.webhook(envTenant.code, envSecret))
}

func TestPG_WithoutKeyStillHonoursSuspension(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	envTenant, dbTenant := addTenant(t, pool), addTenant(t, pool)
	h := start(t, pool, false, envTenant, dbTenant)
	require.Equal(t, 200, h.webhook(envTenant.code, envSecret))
	require.Equal(t, 200, h.webhook(dbTenant.code, envSecret))

	h.connect(dbTenant, "runtime-secret-one-0123456789abcdef")
	h.eventually(401, func() int { return h.webhook(dbTenant.code, envSecret) }, "a row with secrets must not fall back to env")
	require.Equal(t, 401, h.webhook(dbTenant.code, "runtime-secret-one-0123456789abcdef"))
	h.exec(`UPDATE tenants SET status = 'SUSPENDED' WHERE id = $1`, envTenant.id)
	h.eventually(401, func() int { return h.webhook(envTenant.code, envSecret) }, "suspended without a key")
	h.exec(`UPDATE tenants SET status = 'ACTIVE' WHERE id = $1`, envTenant.id)
	h.eventually(200, func() int { return h.webhook(envTenant.code, envSecret) }, "active again")
	h.exec(`INSERT INTO broker_connections (tenant_id, enabled) VALUES ($1, FALSE)`, envTenant.id)
	h.eventually(401, func() int { return h.webhook(envTenant.code, envSecret) }, "enabled=false without a key")
}

func TestPG_OldSchemaServesBrokersButNoAdmins(t *testing.T) {
	pool := openPool(t, "BROKER_PG_OLD_TEST_DSN")
	envTenant := addTenant(t, pool)
	srv, hits := statementServer(t)
	t.Setenv("TEST_STATEMENT_SOURCES", fmt.Sprintf("%s|%s|%s|pull-token", envTenant.code, envTenant.id, srv.URL))
	h := start(t, pool, true, envTenant)
	require.Equal(t, 200, h.webhook(envTenant.code, envSecret))
	require.Equal(t, 401, h.webhook(envTenant.code, "wrong-secret-0123456789abcdef0123456"))

	pulled := func() int {
		return h.count(`SELECT COUNT(*) FROM broker_statements WHERE tenant_id = $1 AND status = 'PROCESSED' AND source = 'PULL'`, envTenant.id)
	}
	h.eventually(1, pulled, "scheduled pull on the old schema")
	require.EqualValues(t, 1, hits.Load())

	admin := h.addAdmin("SUPER_ADMIN")
	require.Equal(t, map[string]int{"upload": 503, "partners": 503, "csv": 503, "pull": 503}, h.callAll(envTenant, admin))
	require.EqualValues(t, 1, hits.Load())
	require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM broker_statements WHERE tenant_id = $1`, envTenant.id))
}

// callAll sends one request to every admin route.
func (h *harness) callAll(tn tenant, admin uuid.UUID) map[string]int {
	h.t.Helper()
	base := "/api/v1/brokers/" + tn.code
	body, ct := csvForm(h.t, tn)
	return map[string]int{
		"upload":   h.admin(http.MethodPost, base+"/statements", statementJSON, "application/json", admin),
		"partners": h.admin(http.MethodGet, base+"/partners", nil, "", admin),
		"csv":      h.admin(http.MethodPost, "/api/v1/brokers/reports/csv", body, ct, admin),
		"pull":     h.admin(http.MethodPost, base+"/statements/pull?date=2026-10-22", nil, "", admin),
	}
}

func TestPG_RevokedAdminToken(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	tn := addTenant(t, pool)
	h := start(t, pool, true, tn)
	super := h.addAdmin("SUPER_ADMIN")
	partners := func() int {
		return h.admin(http.MethodGet, "/api/v1/brokers/"+tn.code+"/partners", nil, "", super)
	}
	require.Equal(t, 200, partners())
	h.exec(`UPDATE admins SET sessions_revoked_at = NOW() + INTERVAL '1 minute' WHERE id = $1`, super)
	require.Equal(t, map[string]int{"upload": 401, "partners": 401, "csv": 401, "pull": 401}, h.callAll(tn, super))
	h.exec(`UPDATE admins SET sessions_revoked_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, super)
	require.Equal(t, 200, partners(), "a token issued after the cut-off works")
}

func TestPG_BindingExploitLeavesNothing(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	tn := addTenant(t, pool)
	h := start(t, pool, true, tn)
	super := h.addAdmin("SUPER_ADMIN")
	body := `{"schema_version":"1.0","statement_date":"%s","clients":[{"client_id":"attacker","is_partner":true}],
		"accounts":[{"client_id":"attacker","account_number":"777","platform":"MT5","account_type":"STANDARD","currency":"USD","status":"ACTIVE"}],
		"trades":[],"clawbacks":[],"totals":{"trade_count":0,"clawback_count":0,"rebate_total_usd":"0","clawback_total_usd":"0"}}`
	upload := func(date string) int {
		return h.admin(http.MethodPost, "/api/v1/brokers/"+tn.code+"/statements", fmt.Appendf(nil, body, date), "application/json", super)
	}
	const accounts = `SELECT COUNT(*) FROM trading_accounts WHERE tenant_id = $1`
	for _, date := range []string{"0000-01-01", "9999-12-31"} {
		require.Equal(t, 400, upload(date))
	}
	require.Zero(t, h.count(accounts, tn.id))
	require.Zero(t, h.count(`SELECT COUNT(*) FROM broker_clients WHERE tenant_id = $1`, tn.id))

	require.Equal(t, 200, upload("2026-10-22"))
	require.Equal(t, 1, h.count(accounts, tn.id))
	require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND admin_id = $2
		AND new_value->'bindings' = '[{"account_number":"777","client_id":"attacker"}]'::jsonb`, tn.id, super))
}

func TestPG_AdminScopeAndAudit(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	mine, other := addTenant(t, pool), addTenant(t, pool)
	h := start(t, pool, true, mine, other)
	operator := h.addAdmin("OPERATOR", mine)
	super, everywhere := h.addAdmin("SUPER_ADMIN"), h.addAdmin("OPERATOR")

	const events = `SELECT COUNT(*) FROM outbox_messages WHERE key LIKE $1`
	const audits = `SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND admin_id = $2 AND category = 'STATEMENT'`

	require.Equal(t, map[string]int{"upload": 403, "partners": 403, "csv": 403, "pull": 403}, h.callAll(other, operator))
	require.Zero(t, h.count(audits, other.id, operator))
	require.Zero(t, h.count(`SELECT COUNT(*) FROM broker_statements WHERE tenant_id = $1`, other.id))

	// In scope an operator may read and pull, never upload. No source is configured here, so the pull ends in 404.
	h.exec(`UPDATE admins SET all_tenants = TRUE WHERE id = $1`, everywhere)
	for _, id := range []uuid.UUID{operator, everywhere} {
		require.Equal(t, map[string]int{"upload": 403, "partners": 200, "csv": 403, "pull": 404}, h.callAll(mine, id))
		require.Zero(t, h.count(audits, mine.id, id))
	}
	for _, table := range []string{"broker_statements", "trading_accounts", "broker_clients"} {
		require.Zero(t, h.count(`SELECT COUNT(*) FROM `+table+` WHERE tenant_id = $1`, mine.id), table)
	}
	require.Zero(t, h.count(events, mine.id.String()+":%"))

	require.Equal(t, map[string]int{"upload": 200, "partners": 200, "csv": 200, "pull": 404}, h.callAll(mine, super))
	require.Equal(t, 2, h.count(audits, mine.id, super))
	require.Equal(t, 2, h.count(events, mine.id.String()+":%"))
	require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM admin_audit_logs a JOIN broker_statements s ON s.id::text = a.target_id
		WHERE a.admin_id = $1 AND a.action = 'statement.upload' AND a.new_value->>'statement_date' = '2026-10-22'`, super))

	// The role comes from the database, not from the token.
	h.exec(`UPDATE admins SET role = 'OPERATOR', all_tenants = TRUE WHERE id = $1`, super)
	require.Equal(t, map[string]int{"upload": 403, "partners": 200, "csv": 403, "pull": 404}, h.callAll(mine, super))

	h.exec(`UPDATE admins SET status = 'DISABLED' WHERE id = $1`, operator)
	require.Equal(t, map[string]int{"upload": 401, "partners": 401, "csv": 401, "pull": 401}, h.callAll(mine, operator))
	require.Equal(t, 401, h.admin(http.MethodGet, "/api/v1/brokers/"+mine.code+"/partners", nil, "", uuid.New()))
}

// statementServer answers any date with one trade and counts its calls.
func statementServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	hits := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer pull-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var st map[string]any
		_ = json.Unmarshal(statementJSON, &st)
		st["statement_date"] = r.URL.Query().Get("date")
		_ = json.NewEncoder(w).Encode(st)
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

func TestPG_PullFromDatabaseSource(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	srv, hits := statementServer(t)
	for env, want := range map[string]int{"development": 200, "": 404, "production": 404} {
		t.Run("APP_ENV="+env, func(t *testing.T) {
			t.Setenv("APP_ENV", env)
			hits.Store(0)
			tn := addTenant(t, pool)
			h := &harness{t: t, pool: pool}
			operator := h.addAdmin("OPERATOR", tn)
			// The scheduler is off for this tenant; the manual pull must not care.
			h.exec(`INSERT INTO feature_flag_overrides (flag_key, tenant_id, enabled) VALUES ('statement_auto_pull', $1, FALSE)`, tn.id)
			h.exec(`INSERT INTO broker_connections (tenant_id, statement_url) VALUES ($1, $2)`, tn.id, srv.URL)
			cipher, err := security.NewCipher(bytes.Repeat([]byte{9}, 32))
			require.NoError(t, err)
			tok, err := cipher.EncryptWithAAD([]byte("pull-token"), []byte("broker.statement_token:"+tn.id.String()))
			require.NoError(t, err)
			h.exec(`UPDATE broker_connections SET statement_token_enc = $2 WHERE tenant_id = $1`, tn.id, tok)

			h = start(t, pool, true)
			pull := func() int {
				// Everything but the broker code and the date must be ignored.
				return h.admin(http.MethodPost, "/api/v1/brokers/"+tn.code+"/statements/pull?date=2026-10-22&url=http://127.0.0.1:1/&tenant_id="+uuid.NewString(),
					[]byte(`{"url":"http://127.0.0.1:1/","trades":[{"ticket":"forged"}]}`), "application/json", operator)
			}
			require.Equal(t, want, pull())
			if want != 200 {
				require.Zero(t, hits.Load())
				return
			}
			require.EqualValues(t, 1, hits.Load(), "only the manual pull may run while the flag is off")
			require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND action = 'statement.pull' AND admin_id = $2`, tn.id, operator))
			require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM outbox_messages WHERE key LIKE $1`, tn.id.String()+":%"))
			require.Zero(t, h.count(`SELECT COUNT(*) FROM outbox_messages WHERE key LIKE $1 AND convert_from(payload, 'UTF8') LIKE '%forged%'`, tn.id.String()+":%"))

			h.exec(`DELETE FROM feature_flag_overrides WHERE tenant_id = $1`, tn.id)
			start(t, pool, true)
			require.Eventually(t, func() bool { return hits.Load() > 1 }, 5*time.Second, 50*time.Millisecond, "scheduled pull with the flag on")

			h.exec(`UPDATE tenants SET status = 'SUSPENDED' WHERE id = $1`, tn.id)
			h.eventually(409, pull, "a suspended tenant cannot be pulled")
		})
	}
}

func TestPG_StatementAutoPullFlag(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	on, off := addTenant(t, pool), addTenant(t, pool)
	_, err = tx.Exec(ctx, `INSERT INTO feature_flag_overrides (flag_key, tenant_id, enabled) VALUES
		('statement_auto_pull', $1, TRUE), ('statement_auto_pull', $2, FALSE)`, on.id, off.id)
	require.NoError(t, err)
	repo := repository.NewBrokerConnectionRepository(tx)
	check := func(tn uuid.UUID, want bool) {
		t.Helper()
		got, err := repo.StatementAutoPull(ctx, tn)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	check(on.id, true)
	check(off.id, false)
	check(uuid.New(), true)
	_, err = tx.Exec(ctx, `UPDATE feature_flags SET enabled = FALSE WHERE key = 'statement_auto_pull'`)
	require.NoError(t, err)
	check(on.id, false)
}

// call sends an admin request and decodes the response's data.
func (h *harness) call(method, path string, body []byte, admin uuid.UUID, out any) int {
	h.t.Helper()
	tok, err := h.keys.Signer.GenerateAdminAccessToken(admin.String(), "OPERATOR")
	require.NoError(h.t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.e.ServeHTTP(rec, req)
	if out != nil {
		var wrapped struct {
			Data json.RawMessage `json:"data"`
		}
		require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &wrapped), rec.Body.String())
		require.NoError(h.t, json.Unmarshal(wrapped.Data, out), rec.Body.String())
	}
	return rec.Code
}

type submission struct {
	ID               uuid.UUID `json:"id"`
	StatementDate    string    `json:"statement_date"`
	FileName         string    `json:"file_name"`
	TradeCount       int       `json:"trade_count"`
	RebateTotalUSD   string    `json:"rebate_total_usd"`
	Status           string    `json:"status"`
	RejectReason     string    `json:"reject_reason"`
	SubmittedByEmail string    `json:"submitted_by_email"`
}

func daysAgo(n int) string { return time.Now().UTC().AddDate(0, 0, -n).Format(time.DateOnly) }

// submissionJSON is statementJSON for a recent day, since submissions refuse old dates.
func submissionJSON(days int) []byte {
	return bytes.Replace(statementJSON, []byte(`"statement_date":"2026-10-22"`), fmt.Appendf(nil, `"statement_date":%q`, daysAgo(days)), 1)
}

func TestPG_SubmissionLimits(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	tn, other := addTenant(t, pool), addTenant(t, pool)
	h := start(t, pool, true, tn, other)
	broker, super := h.addAdmin("TENANT", tn, other), h.addAdmin("SUPER_ADMIN")
	submit := "/api/v1/brokers/" + tn.code + "/submissions"

	require.Equal(t, 422, h.call(http.MethodPost, submit, submissionJSON(91), broker, nil))
	require.Equal(t, 201, h.call(http.MethodPost, submit, submissionJSON(90), broker, nil))

	codes := make([]int, 20)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i] = h.call(http.MethodPost, submit, submissionJSON(i+1), broker, nil) })
	}
	wg.Wait()
	slices.Sort(codes)
	require.Equal(t, append(slices.Repeat([]int{201}, 9), slices.Repeat([]int{409}, 11)...), codes)
	const pending = `SELECT COUNT(*) FROM statement_submissions WHERE tenant_id = $1 AND status = 'PENDING'`
	require.Equal(t, 10, h.count(pending, tn.id))
	require.Equal(t, 201, h.call(http.MethodPost, "/api/v1/brokers/"+other.code+"/submissions", submissionJSON(1), broker, nil), "the limit is per tenant")

	var id uuid.UUID
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT id FROM statement_submissions WHERE tenant_id = $1 LIMIT 1`, tn.id).Scan(&id))
	require.Equal(t, 200, h.call(http.MethodPost, "/api/v1/brokers/submissions/"+id.String()+"/reject", []byte(`{"reason":"x"}`), super, nil))
	require.Equal(t, 201, h.call(http.MethodPost, submit, submissionJSON(30), broker, nil), "a review frees a place")
}

func TestPG_TenantAccountOnlySubmits(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	mine, other := addTenant(t, pool), addTenant(t, pool)
	h := start(t, pool, true, mine, other)
	broker, super := h.addAdmin("TENANT", mine), h.addAdmin("SUPER_ADMIN")
	h.exec(`INSERT INTO ingest_failures (tenant_id, source, kind, ref, payload, reason) VALUES ($1, 'STATEMENT', 'TRADE', 'T-5', '{}', 'x')`, mine.id)
	var failure uuid.UUID
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT id FROM ingest_failures WHERE tenant_id = $1`, mine.id).Scan(&failure))

	require.Equal(t, map[string]int{"upload": 403, "partners": 403, "csv": 403, "pull": 403}, h.callAll(mine, broker))

	submit := "/api/v1/brokers/" + mine.code + "/submissions"
	var sub submission
	require.Equal(t, 201, h.call(http.MethodPost, submit+"?file_name=day.json", submissionJSON(1), broker, &sub))
	require.Equal(t, submission{ID: sub.ID, StatementDate: daysAgo(1), FileName: "day.json", TradeCount: 1, RebateTotalUSD: "8",
		Status: "PENDING", SubmittedByEmail: broker.String() + "@x"}, sub)
	require.Equal(t, 409, h.call(http.MethodPost, submit, submissionJSON(1), broker, nil), "one pending submission per date")
	require.Equal(t, 400, h.call(http.MethodPost, submit, bytes.Replace(submissionJSON(1), []byte(`"rebate_total_usd":"8"`), []byte(`"rebate_total_usd":"9"`), 1), broker, nil))

	id := sub.ID.String()
	for _, path := range []string{"/submissions/" + id + "/approve", "/submissions/" + id + "/reject", "/ingest-failures/" + failure.String() + "/retry"} {
		require.Equal(t, 403, h.call(http.MethodPost, "/api/v1/brokers"+path, []byte(`{"reason":"x"}`), broker, nil), path)
	}
	foreign := "/api/v1/brokers/" + other.code + "/submissions"
	require.Equal(t, 201, h.call(http.MethodPost, foreign, submissionJSON(1), super, nil))
	require.Equal(t, 403, h.call(http.MethodGet, foreign, nil, broker, nil))
	require.Equal(t, 403, h.call(http.MethodPost, foreign, submissionJSON(1), broker, nil))

	var list []submission
	require.Equal(t, 200, h.call(http.MethodGet, submit, nil, broker, &list))
	require.Equal(t, []submission{sub}, list)
	require.Zero(t, h.count(`SELECT COUNT(*) FROM broker_statements WHERE tenant_id = $1`, mine.id), "a submission moves nothing")
	require.Zero(t, h.count(`SELECT COUNT(*) FROM outbox_messages WHERE key LIKE $1`, mine.id.String()+":%"))
}

func TestPG_SubmissionReview(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	tn := addTenant(t, pool)
	h := start(t, pool, true, tn)
	broker, operator, super := h.addAdmin("TENANT", tn), h.addAdmin("OPERATOR", tn), h.addAdmin("SUPER_ADMIN")
	submit := func() string {
		var sub submission
		require.Equal(t, 201, h.call(http.MethodPost, "/api/v1/brokers/"+tn.code+"/submissions", submissionJSON(1), broker, &sub))
		return "/api/v1/brokers/submissions/" + sub.ID.String()
	}

	first := submit()
	require.Equal(t, 403, h.call(http.MethodPost, first+"/approve", nil, operator, nil))
	require.Equal(t, 400, h.call(http.MethodPost, first+"/reject", []byte(`{"reason":" "}`), super, nil))
	var rejected submission
	require.Equal(t, 200, h.call(http.MethodPost, first+"/reject", []byte(`{"reason":"wrong day"}`), super, &rejected))
	require.Equal(t, []string{"REJECTED", "wrong day"}, []string{rejected.Status, rejected.RejectReason})
	require.Equal(t, 409, h.call(http.MethodPost, first+"/approve", nil, super, nil))
	require.Zero(t, h.count(`SELECT COUNT(*) FROM broker_statements WHERE tenant_id = $1`, tn.id))

	second := submit()
	codes := make([]int, 6)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i] = h.call(http.MethodPost, second+"/approve", nil, super, nil) })
	}
	wg.Wait()
	slices.Sort(codes)
	require.Equal(t, []int{200, 409, 409, 409, 409, 409}, codes)
	require.Equal(t, 409, h.call(http.MethodPost, second+"/approve", nil, super, nil))
	require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM broker_statements WHERE tenant_id = $1 AND source = 'UPLOAD' AND status = 'PROCESSED'`, tn.id))
	require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM broker_statements WHERE tenant_id = $1`, tn.id), "a lost race is not a failed statement")
	require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM outbox_messages WHERE key LIKE $1`, tn.id.String()+":%"))
	require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND admin_id = $2 AND action = 'statement.submission_approve'`, tn.id, super))
	require.Equal(t, 2, h.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE tenant_id = $1 AND admin_id = $2 AND action = 'statement.submit'`, tn.id, broker))
}

func TestPG_RetryRoute(t *testing.T) {
	pool := openPool(t, "BROKER_PG_TEST_DSN")
	tn, other := addTenant(t, pool), addTenant(t, pool)
	h := start(t, pool, true, tn, other)
	operator, stranger := h.addAdmin("OPERATOR", tn), h.addAdmin("OPERATOR", other)
	add := func(source, ref, payload string) string {
		id := uuid.New()
		h.exec(`INSERT INTO ingest_failures (id, tenant_id, source, kind, ref, statement_date, payload, reason) VALUES ($1, $2, $3, 'TRADE', $4, '2026-10-22', $5, 'x')`,
			id, tn.id, source, ref, payload)
		return "/api/v1/brokers/ingest-failures/" + id.String() + "/retry"
	}
	const line = `{"ticket":"%s","account_number":"1","symbol":"EURUSD","lots":"%s","close_time":"2026-10-22T10:00:00Z","rebate_amount":"8","rebate_currency":"USD"}`
	good, bad := add("STATEMENT", "R-1", fmt.Sprintf(line, "R-1", "1")), add("STATEMENT", "R-2", fmt.Sprintf(line, "R-2", "0"))
	require.Equal(t, 403, h.call(http.MethodPost, good, nil, stranger, nil))
	require.Equal(t, 200, h.call(http.MethodPost, good, nil, operator, nil))
	require.Equal(t, 409, h.call(http.MethodPost, good, nil, operator, nil))
	require.Equal(t, 422, h.call(http.MethodPost, bad, nil, operator, nil))
	require.Equal(t, 422, h.call(http.MethodPost, add("WALLET", "R-3", `{}`), nil, operator, nil))
	require.Equal(t, 404, h.call(http.MethodPost, "/api/v1/brokers/ingest-failures/"+uuid.NewString()+"/retry", nil, operator, nil))
	require.Equal(t, 1, h.count(`SELECT COUNT(*) FROM outbox_messages WHERE key LIKE $1`, tn.id.String()+":%"))
	require.Equal(t, 2, h.count(`SELECT COUNT(*) FROM admin_audit_logs WHERE admin_id = $1 AND action = 'statement.failure_retry'`, operator))
	require.Equal(t, 1, h.count(`SELECT attempts - 1 FROM ingest_failures WHERE tenant_id = $1 AND ref = 'R-2'`, tn.id))
}
