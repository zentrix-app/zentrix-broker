package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

func eventTypes(env brokerv1.WebhookEnvelope) (types []string) {
	for _, e := range env.Events {
		types = append(types, e.EventType)
	}
	return types
}

func TestAnUndeliveredAccountGoesBetweenClientsAndTrades(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	h.down = true
	h.post(t, "/sim/clients", map[string]any{"client_id": "sim-an", "tier": "F0", "open_account": "USD"})
	number := accountOf(t, h, "sim-an")
	again, err := LoadState(h.state.path)
	if err != nil || again.UndeliveredAccounts[number] == 0 {
		t.Fatalf("a restart forgets the account: %v %v", again.UndeliveredAccounts, err)
	}

	h.down = false
	sent := len(h.received)
	h.post(t, "/sim/trades", map[string]any{"account_number": number})
	got := eventTypes(h.received[sent])
	if len(got) != 3 || got[0] != brokerv1.EventClientUpsert || got[1] != brokerv1.EventAccountUpsert || got[2] != brokerv1.EventTradeClosed {
		t.Fatalf("sent %v", got)
	}
	h.post(t, "/sim/trades", map[string]any{"account_number": number})
	if got := eventTypes(h.received[sent+1]); len(got) != 1 || len(h.state.UndeliveredAccounts) != 0 {
		t.Fatalf("a delivered account was sent again: %v", got)
	}

	// An account of the caller goes behind a client who still waits.
	h.refuse = "sim-an"
	h.post(t, "/sim/clients", map[string]any{"client_id": "sim-an", "email": "sim-an@" + noInboxDomain, "name": "An"})
	h.refuse = ""
	h.post(t, "/sim/accounts", map[string]any{"client_id": "sim-an"})
	if got := eventTypes(h.received[len(h.received)-1]); len(got) != 2 || got[0] != brokerv1.EventClientUpsert || got[1] != brokerv1.EventAccountUpsert {
		t.Fatalf("sent %v", got)
	}
}

func TestATradeIsSentAgainAfterAnOutage(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	now := time.Now().UTC()
	h.broker.now = func() time.Time { return now }
	acc := accountOf(t, h, "sim-hung")
	h.post(t, "/sim/trades", map[string]any{"account_number": acc, "drop_webhook": true})

	h.down = true
	out := h.post(t, "/sim/trades", map[string]any{"account_number": acc})
	if tr := out["trades"].([]any)[0].(map[string]any); tr["webhook_status"] != WebhookPending || tr["webhook_error"] != "HTTP 503" {
		t.Fatalf("trade %v", tr)
	}
	tries := func() int { return len(h.webhooks(t).Deliveries) }
	before := tries()
	h.broker.sendTrades(t.Context())
	if tries() != before {
		t.Fatal("sent again before its time")
	}
	now = now.Add(webhookRetryFirst)
	h.broker.sendTrades(t.Context())
	tr := h.state.Trades[1]
	if tries() != before+1 || tr.WebhookAttempts != 2 || !tr.WebhookRetryAt.Equal(now.Add(2*webhookRetryFirst)) {
		t.Fatalf("after a second try %+v", tr)
	}

	// Another simulator process takes over from the state file.
	again, err := LoadState(h.state.path)
	if err != nil {
		t.Fatal(err)
	}
	h.broker.state, h.down = again, false
	sent := len(h.received)
	h.broker.sendTrades(t.Context())
	if len(h.received) != sent {
		t.Fatal("a restart forgets the wait")
	}
	now = now.Add(2 * webhookRetryFirst) // still within the 5 minutes a signature lasts
	h.broker.sendTrades(t.Context())
	h.broker.sendTrades(t.Context())
	tr = again.Trades[1]
	if len(h.received) != sent+1 || len(h.received[sent].Events) != 1 || tr.WebhookStatus != WebhookDelivered || !tr.WebhookDelivered || tr.WebhookRetryAt != nil {
		t.Fatalf("webhooks %d, trade %+v", len(h.received)-sent, tr)
	}
	if dropped := again.Trades[0]; dropped.WebhookStatus != WebhookDropped {
		t.Fatalf("a trade dropped on purpose was sent: %+v", dropped)
	}
}

func TestOnlyTemporaryFailuresAreSentAgain(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-hung")
	status := func() string {
		h.post(t, "/sim/trades", map[string]any{"account_number": acc})
		return h.state.Trades[len(h.state.Trades)-1].WebhookStatus
	}
	good := h.broker.webhookSecret
	h.broker.webhookSecret = []byte("another secret, so the answer is 401")
	if got := status(); got != WebhookFailed {
		t.Fatalf("after a 401: %s", got)
	}
	h.broker.webhookSecret = good
	h.refuse = "XAUUSD"
	if got := status(); got != WebhookFailed {
		t.Fatalf("after a refused line: %s", got)
	}
	h.refuse = ""
	h.put(t, "/sim/config", map[string]any{"webhook_url": "http://127.0.0.1:1/hook"})
	if got := status(); got != WebhookPending {
		t.Fatalf("after a network error: %s", got)
	}
	// Asking for it sends it at once.
	h.put(t, "/sim/config", map[string]any{"webhook_url": ""})
	last := h.state.Trades[len(h.state.Trades)-1]
	h.post(t, "/sim/trades/"+last.Ticket+"/resend", nil)
	if last.WebhookStatus != WebhookDelivered {
		t.Fatalf("resent %+v", last)
	}
	for r, want := range map[int]bool{0: true, http.StatusBadGateway: true, http.StatusBadRequest: false, http.StatusOK: false} {
		if (PushResult{Status: r}).temporary() != want {
			t.Errorf("status %d: temporary is not %v", r, want)
		}
	}
}

func TestWebhookRetryDelayIsBounded(t *testing.T) {
	for attempts, want := range map[int]time.Duration{1: webhookRetryFirst, 2: 2 * webhookRetryFirst, 6: 160 * time.Second, 7: webhookRetryMax, 100000: webhookRetryMax} {
		if got := webhookRetryDelay(attempts); got != want {
			t.Errorf("%d: %s, want %s", attempts, got, want)
		}
	}
}
