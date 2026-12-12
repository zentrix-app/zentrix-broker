package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

type webhooksResponse struct {
	WebhookURL        string     `json:"webhook_url"`
	DefaultWebhookURL string     `json:"default_webhook_url"`
	Deliveries        []Delivery `json:"deliveries"`
}

func (h *harness) webhooks(t *testing.T) webhooksResponse {
	t.Helper()
	resp, err := http.Get(h.sim.URL + "/sim/webhooks")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out webhooksResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWebhookLogRecordsEveryPathNewestFirst(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-minh")

	out := h.post(t, "/sim/positions", map[string]any{"account_number": acc, "symbol": "XAUUSD", "side": "BUY", "lots": "0.10"})
	ticket := out["position"].(map[string]any)["ticket"].(string)
	h.post(t, "/sim/positions/"+ticket+"/close", map[string]any{"drop_webhook": true})
	h.post(t, "/sim/trades/"+ticket+"/resend", nil)

	log := h.webhooks(t).Deliveries
	if len(log) != 5 {
		t.Fatalf("deliveries %d, want 3 seed + drop + resend", len(log))
	}
	resend, dropped, seed := log[0], log[1], log[4]
	if resend.Source != "resend" || resend.Outcome != DeliveryOK || resend.Status != http.StatusOK || resend.Signature == "" || len(resend.Tickets) != 1 || resend.Tickets[0] != ticket {
		t.Fatalf("resend entry %+v", resend)
	}
	if err := brokerv1.Verify(h.broker.webhookSecret, resend.Timestamp, resend.Signature, []byte(resend.RequestRaw), time.Now()); err != nil {
		t.Fatalf("logged request must replay with its signature: %v", err)
	}
	if dropped.Source != "terminal" || dropped.Outcome != DeliveryDropped || dropped.Status != 0 || dropped.Signature != "" || !json.Valid(dropped.Request) {
		t.Fatalf("dropped entry %+v", dropped)
	}
	if seed.Source != "seed" || len(seed.EventTypes) != 2 || seed.URL != h.broker.webhookURL {
		t.Fatalf("seed entry %+v", seed)
	}
}

func TestWebhookURLCanBeChangedAtRuntime(t *testing.T) {
	h := newHarness(t)
	if code, out := h.put(t, "/sim/config", map[string]any{"webhook_url": "ftp://nope"}); code != http.StatusBadRequest || out["code"] != "INVALID_URL" {
		t.Fatalf("bad url: %d %v", code, out)
	}
	dead := "http://127.0.0.1:1/hook"
	if code, out := h.put(t, "/sim/config", map[string]any{"webhook_url": dead}); code != http.StatusOK || out["webhook_url"] != dead {
		t.Fatalf("set url: %d %v", code, out)
	}
	h.post(t, "/sim/seed", nil)
	w := h.webhooks(t)
	if w.WebhookURL != dead || w.Deliveries[0].URL != dead || w.Deliveries[0].Outcome != DeliveryFailed || w.Deliveries[0].Error == "" {
		t.Fatalf("after override %+v", w.Deliveries[0])
	}
	// Survives a restart through the state file, and empty resets to the default.
	reloaded, err := LoadState(h.state.path)
	if err != nil || reloaded.WebhookURL != dead {
		t.Fatalf("override not persisted: %v %q", err, reloaded.WebhookURL)
	}
	if _, out := h.put(t, "/sim/config", map[string]any{"webhook_url": ""}); out["webhook_url"] != h.broker.webhookURL {
		t.Fatalf("reset: %v", out)
	}
}
