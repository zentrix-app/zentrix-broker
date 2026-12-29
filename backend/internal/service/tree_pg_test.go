//go:build pgintegration

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts"
)

type treeHarness struct {
	t      *testing.T
	p      *Processor
	pool   *pgxpool.Pool
	tenant uuid.UUID
}

func newTreeHarness(t *testing.T) *treeHarness {
	_, pool, tenant, _ := pgSetup(t)
	return &treeHarness{t, outboxProcessor(pool), pool, tenant}
}

func (h *treeHarness) webhook(events ...entity.WebhookEvent) {
	h.t.Helper()
	res, err := h.p.ProcessWebhook(context.Background(), h.tenant, webhook(events...))
	require.NoError(h.t, err)
	require.Zero(h.t, res.Rejected, "%+v", res.Errors)
}

func (h *treeHarness) statement(date string, clients ...entity.ClientUpsert) {
	h.t.Helper()
	st := statement(nil, nil)
	st.StatementDate, st.Clients = date, clients
	res, err := h.p.ProcessStatement(context.Background(), h.tenant, st, entity.StatementSourcePull)
	require.NoError(h.t, err)
	require.Zero(h.t, res.Rejected, "%+v", res.Errors)
}

// place is "tier parent since pending problem" of a client; an unset value is "-".
func (h *treeHarness) place(client string) string {
	h.t.Helper()
	return scan[string](h.t, h.pool, `SELECT concat_ws(' ', COALESCE(tier, '-'), COALESCE(parent_client_id, '-'),
		COALESCE(to_char(tier_since AT TIME ZONE 'UTC', 'MM-DD"T"HH24:MI'), '-'), tier_pending, COALESCE(tier_problem, '-'))
		FROM broker_clients WHERE tenant_id = $1 AND external_client_id = $2`, h.tenant, client)
}

func (h *treeHarness) events() int {
	h.t.Helper()
	return scan[int](h.t, h.pool, `SELECT COUNT(*)::int FROM outbox_messages WHERE topic = 'broker.tree-events' AND key = $1`, h.tenant.String())
}

// applied stands in for wallet-svc.
func (h *treeHarness) applied() {
	h.t.Helper()
	_, err := h.pool.Exec(context.Background(), `UPDATE broker_clients SET tier_pending = FALSE WHERE tenant_id = $1`, h.tenant)
	require.NoError(h.t, err)
}

func at(hour int) time.Time { return time.Date(2026, 10, 20, hour, 0, 0, 0, time.UTC) }

func hung(tier, parent string, since *time.Time) entity.ClientUpsert {
	return entity.ClientUpsert{ClientID: "hung", Tier: tier, ParentClientID: parent, TierSince: since}
}

func TestPG_TreeStoresOnlyRealChanges(t *testing.T) {
	h := newTreeHarness(t)
	h.webhook(clientEvent(t, at(9), hung("F2", "lan", nil)), clientEvent(t, at(9), entity.ClientUpsert{ClientID: "lan", Tier: "F1", ParentClientID: "minh"}))
	require.Equal(t, "F2 lan 10-20T09:00 t -", h.place("hung"))
	require.Equal(t, 1, h.events(), "one event per batch")
	var ev contracts.TreeChanged
	require.NoError(t, json.Unmarshal(scan[[]byte](t, h.pool, `SELECT payload FROM outbox_messages WHERE topic = 'broker.tree-events' AND key = $1`, h.tenant.String()), &ev))
	require.Equal(t, contracts.TreeChanged{SchemaVersion: 1, TenantID: h.tenant}, ev)
	h.applied()

	// The same position again, by webhook and by a later statement.
	h.webhook(clientEvent(t, at(10), hung("F2", "lan", nil)))
	h.statement("2026-10-21", hung("F2", "lan", nil))
	require.Equal(t, "F2 lan 10-20T09:00 f -", h.place("hung"))
	// A line without a tier keeps the position.
	h.statement("2026-10-22", entity.ClientUpsert{ClientID: "hung", IsPartner: true})
	require.Equal(t, "F2 lan 10-20T09:00 f -", h.place("hung"))
	require.Equal(t, 1, h.events())

	// Another start is a change, and so is losing the agent; either clears the old problem.
	since := at(8)
	h.statement("2026-10-22", hung("F2", "lan", &since))
	require.Equal(t, "F2 lan 10-20T08:00 t -", h.place("hung"))
	_, err := h.pool.Exec(context.Background(), `UPDATE broker_clients SET tier_problem = 'parent_unknown' WHERE tenant_id = $1`, h.tenant)
	require.NoError(t, err)
	h.statement("2026-10-22", hung("F2", "lan", nil))
	require.Equal(t, "F2 lan 10-20T08:00 t parent_unknown", h.place("hung"), "a repeated line leaves a waiting row alone")
	h.statement("2026-10-23", hung("F2", "", nil))
	require.Equal(t, "F2 - 10-23T00:00 t -", h.place("hung"))
	require.Equal(t, 3, h.events())
}

func TestPG_TreeOlderReportLoses(t *testing.T) {
	h := newTreeHarness(t)
	named := hung("F2", "lan", nil)
	named.Name = "Hung"
	h.webhook(clientEvent(t, at(10), named))
	h.applied()

	stale := hung("F2", "old", nil)
	stale.Name = "Old"
	h.webhook(clientEvent(t, at(9), stale))
	// The statement of the day, dated 00:00 and explicit about an earlier start, arrives late.
	early := at(8)
	stale.TierSince = &early
	h.statement("2026-10-20", stale)
	require.Equal(t, "F2 lan 10-20T10:00 f -", h.place("hung"))
	require.Equal(t, 1, h.events())
	const name = `SELECT display_name FROM broker_clients WHERE tenant_id = $1 AND external_client_id = 'hung'`
	require.Equal(t, "Hung", scan[string](t, h.pool, name, h.tenant))

	// Newer lines without a tier do not make an older tree report out of a newer one, nor drop the name.
	h.webhook(clientEvent(t, at(12), entity.ClientUpsert{ClientID: "hung"}))
	h.webhook(clientEvent(t, at(11), hung("F1", "minh", nil)))
	require.Equal(t, "F1 minh 10-20T11:00 t -", h.place("hung"))
	require.Equal(t, "Hung", scan[string](t, h.pool, name, h.tenant))
}

// The webhook of 15:00 was lost: only the statement of that day, dated 00:00, tells about the move.
func TestPG_TreeStatementRecoversALostWebhook(t *testing.T) {
	h := newTreeHarness(t)
	h.webhook(clientEvent(t, at(10), hung("F2", "lan", nil)))
	h.applied()
	moved := at(15)
	h.statement("2026-10-20", hung("F2", "hoa", &moved))
	require.Equal(t, "F2 hoa 10-20T15:00 t -", h.place("hung"))
	require.Equal(t, 2, h.events())

	// It ranks as of 15:00: a webhook of 14:00 that arrives now is older, one of 16:00 is newer.
	h.webhook(clientEvent(t, at(14), hung("F2", "lan", nil)))
	require.Equal(t, "F2 hoa 10-20T15:00 t -", h.place("hung"))
	h.webhook(clientEvent(t, at(16), hung("F2", "lan", nil)))
	h.statement("2026-10-20", hung("F2", "hoa", &moved))
	require.Equal(t, "F2 lan 10-20T16:00 t -", h.place("hung"))
}

func TestPG_TreeF0NamedAgainIsAChange(t *testing.T) {
	h := newTreeHarness(t)
	f0 := func(id string) entity.ClientUpsert { return entity.ClientUpsert{ClientID: id, Tier: "F0"} }
	h.webhook(clientEvent(t, at(9), f0("minh")))
	h.webhook(clientEvent(t, at(10), f0("an")))
	h.applied()
	h.webhook(clientEvent(t, at(11), f0("an")))
	require.Equal(t, "F0 - 10-20T10:00 f -", h.place("an"))
	require.Equal(t, 2, h.events())

	h.webhook(clientEvent(t, at(12), f0("minh")))
	require.Equal(t, "F0 - 10-20T12:00 t -", h.place("minh"))
	require.Equal(t, 3, h.events())
	h.applied()
	h.webhook(clientEvent(t, at(13), f0("minh")))
	require.Equal(t, "F0 - 10-20T12:00 f -", h.place("minh"))
	require.Equal(t, 3, h.events())
}

func TestPG_TreeLaterNameIsSentOn(t *testing.T) {
	h := newTreeHarness(t)
	line := func(tier, name string) entity.ClientUpsert {
		return entity.ClientUpsert{ClientID: "hung", Tier: tier, Name: name}
	}
	h.webhook(clientEvent(t, at(9), line("F2", "")))
	h.applied()
	h.webhook(clientEvent(t, at(10), line("F2", "Hung")))
	require.Equal(t, "F2 - 10-20T09:00 t -", h.place("hung"), "same position, to be read again")
	require.Equal(t, 2, h.events())
	h.applied()
	h.webhook(clientEvent(t, at(11), line("", "Hung Nguyen")))
	require.Equal(t, 3, h.events())
	h.applied()
	h.webhook(clientEvent(t, at(12), line("F2", "Hung Nguyen")), clientEvent(t, at(8), line("F2", "Old")))
	require.Equal(t, "F2 - 10-20T09:00 f -", h.place("hung"))
	require.Equal(t, 3, h.events(), "nothing new")

	h.webhook(clientEvent(t, at(9), entity.ClientUpsert{ClientID: "minh", Tier: "F0"}))
	h.applied()
	h.webhook(clientEvent(t, at(10), entity.ClientUpsert{ClientID: "minh", Name: "Minh"}))
	require.Equal(t, "F0 - 10-20T09:00 f -", h.place("minh"), "a name does not claim the place again")
}

func TestPG_TreeRetriedLineSendsItsEvent(t *testing.T) {
	h := newTreeHarness(t)
	ctx := context.Background()
	id := uuid.New()
	_, err := h.pool.Exec(ctx, `INSERT INTO ingest_failures (id, tenant_id, source, kind, ref, payload, reason)
		VALUES ($1, $2, 'WEBHOOK', 'CLIENT', 'minh', $3, 'x')`, id, h.tenant,
		`{"event_id":"e","event_type":"CLIENT_UPSERT","occurred_at":"2026-10-20T09:00:00Z","data":{"client_id":"minh","is_partner":true,"tier":"F0"}}`)
	require.NoError(t, err)
	f, err := h.p.FindIngestFailure(ctx, id)
	require.NoError(t, err)
	_, err = h.p.RetryIngestFailure(ctx, f, addAdmin(t, h.pool), noHook)
	require.NoError(t, err)
	require.Equal(t, "F0 - 10-20T09:00 t -", h.place("minh"))
	require.Equal(t, 1, h.events())
}
