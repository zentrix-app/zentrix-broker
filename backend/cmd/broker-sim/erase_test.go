package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

type eraseHarness struct {
	*harness
	asked  []brokerv1.PurgeRequest
	status int
	answer string
}

// newEraseHarness answers purges like broker-svc and passes webhooks on to the usual fake.
func newEraseHarness(t *testing.T) *eraseHarness {
	h := &eraseHarness{harness: newHarness(t), status: http.StatusOK, answer: `{"success":true}`}
	hooks := h.zentrix.Config.Handler
	h.zentrix.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/purge") {
			hooks.ServeHTTP(w, r)
			return
		}
		var req brokerv1.PurgeRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		h.asked = append(h.asked, req)
		w.WriteHeader(h.status)
		_, _ = io.WriteString(w, h.answer)
	})
	for _, c := range []map[string]any{
		{"client_id": "minh", "tier": "F0", "open_account": "USD"},
		{"client_id": "lan", "tier": "F1", "parent_client_id": "minh", "open_account": "USD"},
	} {
		h.post(t, "/sim/clients", c)
	}
	return h
}

func (h *eraseHarness) accountOf(client string) string {
	for number, a := range h.state.Accounts {
		if a.ClientID == client {
			return number
		}
	}
	return ""
}

func (h *eraseHarness) call(t *testing.T, method, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	h.sim.Config.Handler.ServeHTTP(rec, req)
	var out struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out.Code
}

func TestResetAccountKeepsTheClient(t *testing.T) {
	h := newEraseHarness(t)
	mine, other := h.accountOf("lan"), h.accountOf("minh")
	for _, number := range []string{mine, other} {
		h.post(t, "/sim/trades", map[string]any{"account_number": number, "count": 2})
	}
	h.post(t, "/sim/positions", map[string]any{"account_number": mine, "symbol": "XAUUSD", "side": "BUY", "lots": "1"})
	if _, err := h.state.SetBalances(mine, decimal.NewFromInt(5)); err != nil {
		t.Fatal(err)
	}

	if status, code := h.call(t, http.MethodPost, "/sim/accounts/"+mine+"/reset"); status != http.StatusOK {
		t.Fatalf("reset: %d %s", status, code)
	}
	if len(h.asked) != 1 || h.asked[0].AccountNumber != mine || h.asked[0].ClientID != "" {
		t.Fatalf("zentrix was asked %+v", h.asked)
	}
	if len(h.state.Trades) != 2 || h.state.Trades[0].AccountNumber != other || len(h.state.Positions) != 0 {
		t.Fatalf("left: %d trades, %d positions", len(h.state.Trades), len(h.state.Positions))
	}
	if !h.state.Balances[mine].Equal(initialBalanceUSD) || h.accountOf("lan") != mine {
		t.Fatalf("balance %s, account %q", h.state.Balances[mine], h.accountOf("lan"))
	}
}

func TestDeleteClientFromBottomUp(t *testing.T) {
	h := newEraseHarness(t)
	number := h.accountOf("lan")
	h.post(t, "/sim/trades", map[string]any{"account_number": number, "count": 1})
	if _, err := h.state.StartSession("lan", h.broker.now()); err != nil {
		t.Fatal(err)
	}
	if status, code := h.call(t, http.MethodDelete, "/sim/clients/minh"); status != http.StatusBadRequest || code != brokerv1.PurgeHasDownline || len(h.asked) != 0 {
		t.Fatalf("with a downline: %d %s, asked %v", status, code, h.asked)
	}
	for _, id := range []string{"lan", "minh"} {
		if status, code := h.call(t, http.MethodDelete, "/sim/clients/"+id); status != http.StatusOK {
			t.Fatalf("delete %s: %d %s", id, status, code)
		}
	}
	s := h.state
	if n := len(s.Clients) + len(s.Accounts) + len(s.Trades) + len(s.Balances) + len(s.Sessions) + len(s.Undelivered); n != 0 {
		t.Fatalf("%d things left", n)
	}
	if status, _ := h.call(t, http.MethodDelete, "/sim/clients/lan"); status != http.StatusNotFound {
		t.Fatalf("again: %d", status)
	}
	h.post(t, "/sim/clients", map[string]any{"client_id": "lan", "tier": "F0", "open_account": "USD"})
}

func TestNothingIsErasedUnlessZentrixDid(t *testing.T) {
	h := newEraseHarness(t)
	number := h.accountOf("lan")
	h.post(t, "/sim/trades", map[string]any{"account_number": number, "count": 1})
	for _, c := range []struct {
		status       int
		answer, code string
	}{
		{http.StatusConflict, `{"message":"m","data":{"code":"ALREADY_RELEASED"}}`, brokerv1.PurgeReleased},
		{http.StatusForbidden, `{"message":"m","data":{"code":"PURGE_DISABLED"}}`, brokerv1.PurgeDisabled},
		{http.StatusServiceUnavailable, `{"message":"m"}`, "ZENTRIX_UNAVAILABLE"},
		{http.StatusOK, `<html>`, "ZENTRIX_UNAVAILABLE"},
	} {
		h.status, h.answer = c.status, c.answer
		for method, path := range map[string]string{http.MethodDelete: "/sim/clients/lan", http.MethodPost: "/sim/accounts/" + number + "/reset"} {
			if status, code := h.call(t, method, path); status != http.StatusConflict || code != c.code {
				t.Errorf("%s: %d %s, want %s", path, status, code, c.code)
			}
		}
	}
	if len(h.state.Trades) != 1 || h.accountOf("lan") != number {
		t.Fatal("something was erased")
	}
}

func TestPaidRebateIsNotForgotten(t *testing.T) {
	h := newEraseHarness(t)
	h.state.Payouts = []*Payout{{ID: "PO-1", ClientID: "lan", Status: PayoutConfirmed}}
	if status, code := h.call(t, http.MethodDelete, "/sim/clients/lan"); status != http.StatusBadRequest || code != "HAS_PAYOUT" {
		t.Fatalf("paid: %d %s", status, code)
	}
	h.state.Payouts[0].Status = PayoutFailed
	if status, code := h.call(t, http.MethodDelete, "/sim/clients/lan"); status != http.StatusOK || len(h.state.Payouts) != 0 {
		t.Fatalf("failed payout: %d %s", status, code)
	}
}
