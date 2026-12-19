package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

func (h *harness) postStatus(t *testing.T, path string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(h.sim.URL+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (h *harness) view(t *testing.T, account string) AccountView {
	t.Helper()
	resp, err := http.Get(h.sim.URL + "/sim/accounts/" + account)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var v AccountView
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTerminalOpenCloseBooksProfitAndPushesTrade(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-minh")
	sent := len(h.received)

	v := h.view(t, acc)
	if !v.Balance.Equal(initialBalanceUSD) || len(v.Positions) != 0 || v.MarginLevel != nil {
		t.Fatalf("fresh account view %+v", v)
	}

	out := h.post(t, "/sim/positions", map[string]any{"account_number": acc, "symbol": "xauusd", "side": "buy", "lots": "1.25"})
	ticket := out["position"].(map[string]any)["ticket"].(string)

	v = h.view(t, acc)
	if len(v.Positions) != 1 || v.Positions[0].Ticket != ticket || !v.Margin.IsPositive() || v.MarginLevel == nil {
		t.Fatalf("view with position %+v", v)
	}

	// Move the price so the position is in profit, then close.
	h.broker.market.bid["XAUUSD"] += 10
	out = h.post(t, "/sim/positions/"+ticket+"/close", nil)
	tr := out["trade"].(map[string]any)
	if tr["ticket"] != ticket || tr["webhook_status"] != WebhookDelivered || tr["rebate_amount"] != "10" {
		t.Fatalf("closed trade %+v", tr)
	}
	if len(h.received) != sent+1 || h.received[sent].Events[0].EventType != brokerv1.EventTradeClosed {
		t.Fatal("close must push one TRADE_CLOSED webhook")
	}
	var line brokerv1.TradeLine
	_ = json.Unmarshal(h.received[sent].Events[0].Data, &line)
	if line.Ticket != ticket || line.Validate() != nil {
		t.Fatalf("pushed line %+v", line)
	}

	v = h.view(t, acc)
	if len(v.Positions) != 0 || !v.Balance.GreaterThan(initialBalanceUSD) {
		t.Fatalf("profit not booked: %+v", v)
	}
	if code, _ := h.postStatus(t, "/sim/positions/"+ticket+"/close", nil); code != http.StatusNotFound {
		t.Fatalf("closing twice: %d", code)
	}
}

func TestTerminalRefusesBadOrders(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-lan")
	// A small balance so 50 lots of gold cannot be margined.
	h.put(t, "/sim/balances", map[string]string{"account_number": acc, "balance_usd": "10000"})

	cases := map[string]map[string]any{
		"INSUFFICIENT_MARGIN": {"account_number": acc, "symbol": "XAUUSD", "side": "BUY", "lots": "50"},
		"INVALID_SL":          {"account_number": acc, "symbol": "XAUUSD", "side": "BUY", "lots": "1", "sl": "9999"},
		"INVALID_TP":          {"account_number": acc, "symbol": "XAUUSD", "side": "SELL", "lots": "1", "tp": "9999"},
		"INVALID_LOTS":        {"account_number": acc, "symbol": "XAUUSD", "side": "BUY", "lots": "0.001"},
		"UNKNOWN_SYMBOL":      {"account_number": acc, "symbol": "DOGEUSD", "side": "BUY", "lots": "1"},
	}
	for want, body := range cases {
		code, out := h.postStatus(t, "/sim/positions", body)
		if code != http.StatusBadRequest || out["code"] != want {
			t.Errorf("%s: got %d %v", want, code, out)
		}
	}
}

func TestTerminalDroppedCloseAndResend(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-hung")
	out := h.post(t, "/sim/positions", map[string]any{"account_number": acc, "symbol": "EURUSD", "side": "SELL", "lots": "0.50"})
	ticket := out["position"].(map[string]any)["ticket"].(string)
	sent := len(h.received)

	out = h.post(t, "/sim/positions/"+ticket+"/close", map[string]any{"drop_webhook": true})
	if out["trade"].(map[string]any)["webhook_status"] != WebhookDropped || len(h.received) != sent {
		t.Fatalf("dropped close %+v", out)
	}
	out = h.post(t, "/sim/trades/"+ticket+"/resend", nil)
	if out["trade"].(map[string]any)["webhook_status"] != WebhookDelivered || len(h.received) != sent+1 {
		t.Fatalf("resend %+v", out)
	}
}

func TestStopLossClosesPosition(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-minh")
	h.post(t, "/sim/positions", map[string]any{"account_number": acc, "symbol": "XAUUSD", "side": "BUY", "lots": "0.10", "sl": "2640"})
	h.broker.market.bid["XAUUSD"] = 2630
	h.broker.checkStops(t.Context())
	if v := h.view(t, acc); len(v.Positions) != 0 {
		t.Fatal("SL hit must close the position")
	}
	tr := h.state.Trades[len(h.state.Trades)-1]
	if tr.CloseReason != CloseSL || !tr.Profit.IsNegative() {
		t.Fatalf("SL trade %+v", tr)
	}
}

func TestCandlesEndAtCurrentPrice(t *testing.T) {
	h := newHarness(t)
	resp, err := http.Get(h.sim.URL + "/sim/candles?symbol=EURUSD&tf=M15&limit=50")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var bars []Candle
	_ = json.NewDecoder(resp.Body).Decode(&bars)
	q, _ := h.broker.market.Quote("EURUSD")
	last, _ := q.Bid.Float64()
	if len(bars) != 50 || bars[49].Close != last || bars[49].Time-bars[48].Time != 900 {
		t.Fatalf("bars %d, last %+v, bid %v", len(bars), bars[len(bars)-1], last)
	}
	for _, b := range bars {
		if b.High < b.Open || b.High < b.Close || b.Low > b.Open || b.Low > b.Close {
			t.Fatalf("bad bar %+v", b)
		}
	}
}

func TestPutBalancesTopsUpAccounts(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	acc := accountOf(t, h, "sim-minh")

	status, out := h.put(t, "/sim/balances", map[string]string{"account_number": acc, "balance_usd": "2500"})
	if status != http.StatusOK || len(out["accounts"].([]any)) != 1 {
		t.Fatalf("one account: %d %v", status, out)
	}
	if v := h.view(t, acc); !v.Balance.Equal(decimal.NewFromInt(2500)) {
		t.Fatalf("balance = %s", v.Balance)
	}

	// Empty body resets every account to the default deposit.
	if status, out = h.put(t, "/sim/balances", map[string]string{}); status != http.StatusOK || len(out["accounts"].([]any)) < 2 {
		t.Fatalf("all accounts: %d %v", status, out)
	}
	if v := h.view(t, acc); !v.Balance.Equal(initialBalanceUSD) {
		t.Fatalf("balance = %s", v.Balance)
	}

	if status, _ = h.put(t, "/sim/balances", map[string]string{"account_number": "999"}); status != http.StatusNotFound {
		t.Fatalf("unknown account: %d", status)
	}
	if status, _ = h.put(t, "/sim/balances", map[string]string{"balance_usd": "-1"}); status != http.StatusBadRequest {
		t.Fatalf("negative: %d", status)
	}
}
