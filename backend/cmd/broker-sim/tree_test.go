package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

// lastClients decodes the client lines of the newest webhook, as broker-svc would.
func (h *harness) lastClients(t *testing.T) map[string]brokerv1.ClientUpsert {
	t.Helper()
	out := map[string]brokerv1.ClientUpsert{}
	for _, ev := range h.received[len(h.received)-1].Events {
		if ev.EventType != brokerv1.EventClientUpsert {
			continue
		}
		var c brokerv1.ClientUpsert
		if err := json.Unmarshal(ev.Data, &c); err != nil {
			t.Fatal(err)
		}
		if err := c.Validate(); err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		out[c.ClientID] = c
	}
	return out
}

func (h *harness) today(t *testing.T) map[string]brokerv1.ClientUpsert {
	t.Helper()
	st, status := h.statement(t, time.Now().UTC().Format(time.DateOnly), "tok")
	if status != http.StatusOK {
		t.Fatalf("statement: %d", status)
	}
	out := map[string]brokerv1.ClientUpsert{}
	for _, c := range st.Clients {
		out[c.ClientID] = c
	}
	return out
}

func placeOf(c brokerv1.ClientUpsert) string { return c.Tier + "/" + c.ParentClientID }

func TestTreeTravelsByWebhookPushAllAndStatement(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	want := map[string]string{"sim-minh": "F0/", "sim-lan": "F1/sim-minh", "sim-hung": "F2/sim-lan", "sim-mai": "F2/sim-lan"}
	for id, c := range h.today(t) {
		if placeOf(c) != want[id] || c.TierSince == nil || c.Name == "" {
			t.Fatalf("%s: %+v, want %s", id, c, want[id])
		}
	}

	clock := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	h.broker.now = func() time.Time { return clock }
	hung := map[string]any{"client_id": "sim-hung", "email": "hung@example.com", "name": "Hung", "tier": "f2"}
	h.post(t, "/sim/clients", hung)
	sent := h.lastClients(t)
	if c := sent["sim-hung"]; len(sent) != 1 || placeOf(c) != "F2/" || !c.TierSince.Equal(clock) || c.Name != "Hung" {
		t.Fatalf("webhook %+v", sent)
	}
	if got := h.today(t)["sim-hung"]; !reflect.DeepEqual(got, sent["sim-hung"]) {
		t.Fatalf("statement %+v, webhook %+v", got, sent["sim-hung"])
	}

	// The same place again, and an update that does not mention it, keep its start.
	since := clock
	clock = clock.Add(time.Minute)
	h.post(t, "/sim/clients", hung)
	delete(hung, "tier")
	h.post(t, "/sim/clients", hung)
	if c := h.lastClients(t)["sim-hung"]; placeOf(c) != "F2/" || !c.TierSince.Equal(since) {
		t.Fatalf("repeated place %+v", c)
	}
	h.post(t, "/sim/push-all", nil)
	if got := h.lastClients(t); !reflect.DeepEqual(got, h.today(t)) {
		t.Fatalf("push-all %+v", got)
	}
}

func TestAnUndeliveredMoveGoesBeforeTheNextTrade(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	h.post(t, "/sim/clients", map[string]any{"client_id": "sim-an", "tier": "F0"})
	move := map[string]any{"client_id": "sim-lan", "email": "lan@example.com", "name": "Lan", "tier": "F1", "parent_client_id": "sim-an"}
	h.down = true
	if out := h.post(t, "/sim/clients", move); out["webhook"].(map[string]any)["delivered"] != false {
		t.Fatalf("webhook %v", out["webhook"])
	}
	move["name"] = "Lan Anh"
	h.post(t, "/sim/clients", move)
	again, err := LoadState(h.state.path)
	if err != nil || again.Undelivered["sim-lan"] == 0 {
		t.Fatalf("a restart forgets the move: %v %v", again.Undelivered, err)
	}

	h.down = false
	sent := len(h.received)
	trade := map[string]any{"account_number": accountOf(t, h, "sim-hung")}
	h.post(t, "/sim/trades", trade)
	events := h.received[sent].Events
	if c := h.lastClients(t)["sim-lan"]; len(events) != 2 || events[0].EventType != brokerv1.EventClientUpsert || placeOf(c) != "F1/sim-an" || c.Name != "Lan Anh" {
		t.Fatalf("events %+v", events)
	}
	h.post(t, "/sim/trades", trade)
	if events := h.received[sent+1].Events; len(events) != 1 {
		t.Fatalf("a delivered client was sent again: %+v", events)
	}

	// A full webhook has no room for him: he goes ahead in his own.
	h.down = true
	h.post(t, "/sim/clients", move)
	h.down = false
	sent = len(h.received)
	trade["count"] = brokerv1.MaxWebhookEvents
	h.post(t, "/sim/trades", trade)
	if len(h.received) != sent+2 || len(h.received[sent].Events) != 1 || len(h.received[sent+1].Events) != brokerv1.MaxWebhookEvents {
		t.Fatalf("%d webhooks", len(h.received)-sent)
	}
}

func TestARefusedLineIsNotDeliveredAndBlocksNothing(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	h.refuse = "sim-mai"
	mai := h.post(t, "/sim/clients", map[string]any{"client_id": "sim-mai", "email": "mai@example.com", "name": "Mai"})
	if w := mai["webhook"].(map[string]any); w["status"] != float64(http.StatusOK) || w["delivered"] != false || w["error"] != "bad line" {
		t.Fatalf("webhook %v", w)
	}
	if log := h.webhooks(t).Deliveries[0]; log.Outcome != DeliveryFailed || log.Error != "bad line" {
		t.Fatalf("logged %+v", log)
	}
	out := h.post(t, "/sim/trades", map[string]any{"account_number": accountOf(t, h, "sim-hung")})
	if tr := h.state.Trades[0]; out["webhook"].(map[string]any)["delivered"] != true || tr.WebhookStatus != WebhookDelivered {
		t.Fatalf("webhook %v, trade %+v", out["webhook"], tr)
	}
	if h.state.Undelivered["sim-mai"] == 0 || len(h.state.Undelivered) != 1 {
		t.Fatalf("undelivered %v", h.state.Undelivered)
	}

	h.refuse = "EURUSD"
	h.post(t, "/sim/trades", map[string]any{"account_number": accountOf(t, h, "sim-hung"), "symbol": "EURUSD"})
	if tr := h.state.Trades[1]; tr.WebhookStatus != WebhookFailed || tr.WebhookError != "bad line" || len(h.state.Undelivered) != 0 {
		t.Fatalf("trade %+v, undelivered %v", tr, h.state.Undelivered)
	}
}

func TestF0sStandSideBySide(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	h.post(t, "/sim/clients", map[string]any{"client_id": "sim-an", "email": "an@sim.local", "tier": "F0"})
	sent := h.lastClients(t)
	if c := sent["sim-an"]; len(sent) != 1 || placeOf(c) != "F0/" || c.Name != "" {
		t.Fatalf("sent %+v", sent) // the inbox of a client without a name is not his name
	}
	if got := placeOf(h.today(t)["sim-minh"]) + " " + placeOf(h.today(t)["sim-lan"]); got != "F0/ F1/sim-minh" {
		t.Fatalf("the first F0's tree became %s", got)
	}

	// He cannot step down before his F1 has another F0.
	down := map[string]any{"client_id": "sim-minh", "email": "minh@example.com", "tier": "F1", "parent_client_id": "sim-an"}
	if status := h.status(t, "/sim/clients", down); status != http.StatusBadRequest {
		t.Fatalf("an F0 with F1s stepped down: %d", status)
	}
	h.post(t, "/sim/clients", map[string]any{"client_id": "sim-lan", "email": "lan@example.com", "tier": "F1", "parent_client_id": "sim-an"})
	h.post(t, "/sim/clients", down)
	if got := placeOf(h.today(t)["sim-minh"]); got != "F1/sim-an" {
		t.Fatalf("after his F1 left he is %s", got)
	}
}

func (h *harness) status(t *testing.T, path string, body any) int {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(h.sim.URL+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestSimRefusesInvalidPlaces(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	sent := len(h.received)
	for _, place := range []map[string]any{
		{"tier": "F3"}, {"tier": "F0", "parent_client_id": "sim-lan"}, {"tier": "F1"},
		{"tier": "F2", "parent_client_id": "sim-hung"}, {"parent_client_id": "sim-minh"},
	} {
		place["client_id"], place["email"], place["name"] = "sim-hung", "hung@example.com", "changed"
		if status := h.status(t, "/sim/clients", place); status != http.StatusBadRequest {
			t.Errorf("%v: status %d", place, status)
		}
	}
	if c, _ := h.state.Client("sim-hung"); c.Name == "changed" || c.ParentClientID != "sim-lan" || len(h.received) != sent {
		t.Fatalf("a refused update left %+v", c)
	}
}

func TestOldStateFileWithoutTiersLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	old := `{"clients":{"c1":{"client_id":"c1","email":"c1@sim.local","email_verified":true,"name":"C","is_partner":false}},"accounts":{},"next_ticket":1,"next_account":1}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	day, err := st.Statement("2026-10-22")
	if err != nil {
		t.Fatal(err)
	}
	want := brokerv1.ClientUpsert{ClientID: "c1", Name: "C"}
	if len(day.Clients) != 1 || day.Clients[0] != want || want.Validate() != nil {
		t.Fatalf("clients %+v", day.Clients)
	}
}
