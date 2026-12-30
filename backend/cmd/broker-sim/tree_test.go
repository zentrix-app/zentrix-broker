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
