package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func (h *harness) put(t *testing.T, path string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPut, h.sim.URL+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestBotOpensOnScheduleAndClosesAfterHold(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-minh")
	sent := len(h.received)

	var clock atomic.Int64
	start := time.Now()
	clock.Store(start.UnixNano())
	h.broker.now = func() time.Time { return time.Unix(0, clock.Load()) }
	at := func(d time.Duration) { clock.Store(start.Add(d).UnixNano()) }
	botOpen := func() int {
		n := 0
		for _, p := range h.state.OpenPositions() {
			if p.Bot && p.AccountNumber == acc {
				n++
			}
		}
		return n
	}

	cfg := defaultBot()
	cfg.Enabled, cfg.IntervalSec, cfg.HoldSec, cfg.MaxOpen, cfg.Symbols = true, 2, 60, 2, []string{"EURUSD"} // hold 30..90s; steps stay inside the 5 min webhook tolerance
	if _, err := h.state.SetBot(acc, cfg, h.broker.now()); err != nil {
		t.Fatal(err)
	}

	h.broker.runBots(t.Context())
	if botOpen() != 1 {
		t.Fatalf("switching on must open right away, open=%d", botOpen())
	}
	at(time.Second)
	h.broker.runBots(t.Context())
	if botOpen() != 1 {
		t.Fatal("must wait interval_sec before the next order")
	}
	at(2 * time.Second)
	h.broker.runBots(t.Context())
	at(4 * time.Second)
	h.broker.runBots(t.Context())
	if botOpen() != 2 {
		t.Fatalf("max_open caps bot positions, open=%d", botOpen())
	}

	// Past every hold time (max 90s): both close, both are pushed, stats count them.
	at(2 * time.Minute)
	h.broker.runBots(t.Context())
	bot := h.state.Bot(acc)
	if bot.Trades != 2 || !bot.Rebate.IsPositive() {
		t.Fatalf("bot stats %+v", bot)
	}
	if len(h.received) != sent {
		t.Fatal("the price loop must not wait for a webhook")
	}
	h.broker.sendTrades(t.Context())
	if len(h.received) != sent+1 || len(h.received[sent].Events) != 2 {
		t.Fatalf("webhooks %+v, want one with both trades", h.received[sent:])
	}
	for _, tr := range h.state.Trades[len(h.state.Trades)-2:] {
		if !tr.Bot || tr.CloseReason != CloseBot || tr.WebhookStatus != WebhookDelivered {
			t.Fatalf("bot trade %+v", tr)
		}
	}
	// The same tick reopens since the bot is still on.
	if botOpen() != 1 {
		t.Fatalf("bot keeps trading, open=%d", botOpen())
	}

	// Switched off: no new orders, the open one still closes on time.
	cfg.Enabled = false
	_, _ = h.state.SetBot(acc, cfg, h.broker.now())
	at(4 * time.Minute)
	h.broker.runBots(t.Context())
	if botOpen() != 0 || h.state.Bot(acc).Trades != 3 {
		t.Fatalf("after off: open=%d stats=%+v", botOpen(), h.state.Bot(acc))
	}
}

func TestBotDropRateAndValidation(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-lan")

	code, out := h.put(t, "/sim/accounts/"+acc+"/bot", map[string]any{
		"enabled": true, "interval_sec": 2, "hold_sec": 5, "min_lots": "0.10", "max_lots": "0.05",
		"symbols": []string{"XAUUSD"}, "max_open": 1, "drop_rate": 100,
	})
	if code != http.StatusBadRequest || out["code"] != "INVALID_BOT" {
		t.Fatalf("min > max: %d %v", code, out)
	}
	code, out = h.put(t, "/sim/accounts/"+acc+"/bot", map[string]any{
		"enabled": true, "interval_sec": 2, "hold_sec": 5, "min_lots": "0.01", "max_lots": "0.05",
		"symbols": []string{"xauusd"}, "max_open": 1, "drop_rate": 100,
	})
	if code != http.StatusOK || out["bot"].(map[string]any)["enabled"] != true {
		t.Fatalf("enable: %d %v", code, out)
	}
	if v := h.view(t, acc); !v.Bot.Enabled || v.Bot.Symbols[0] != "XAUUSD" {
		t.Fatalf("account view bot %+v", v.Bot)
	}

	sent := len(h.received)
	h.broker.runBots(t.Context())
	for _, p := range h.state.OpenPositions() {
		if p.Bot {
			if p.Lots.LessThan(decimal.RequireFromString("0.01")) || p.Lots.GreaterThan(decimal.RequireFromString("0.05")) {
				t.Fatalf("lots out of range: %s", p.Lots)
			}
			closeAt := *p.CloseAt
			h.broker.now = func() time.Time { return closeAt.Add(time.Second) }
		}
	}
	h.broker.runBots(t.Context())
	h.broker.sendTrades(t.Context())
	if len(h.received) != sent {
		t.Fatal("drop_rate 100 must not push webhooks")
	}
	if tr := h.state.Trades[len(h.state.Trades)-1]; tr.WebhookStatus != WebhookDropped || !tr.Bot {
		t.Fatalf("dropped bot trade %+v", tr)
	}
}
