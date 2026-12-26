package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/shopspring/decimal"
)

func TestRebateLedgerCountsTradesClawbacksAndPayouts(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	cent := h.post(t, "/sim/accounts", map[string]any{"client_id": "sim-hung", "currency": "USC"})
	number := cent["account"].(map[string]any)["account_number"].(string)
	before, _ := h.state.RebateSummary("sim-hung")

	// 1 lot on a cent account pays 800 USC = 8 USD; recalling 300 USC takes 3 USD back.
	h.post(t, "/sim/trades", map[string]any{"account_number": number, "lots": "1", "close_time": "2026-10-22T09:00:00Z"})
	ticket := h.state.Trades[len(h.state.Trades)-1].Ticket
	if _, err := h.state.AddClawback(ticket, decimal.NewFromInt(300), "SCALPING", "2026-10-22"); err != nil {
		t.Fatal(err)
	}
	sum, err := h.state.RebateSummary("sim-hung")
	if err != nil {
		t.Fatal(err)
	}
	if got := sum.Unpaid.Sub(before.Unpaid); !got.Equal(decimal.NewFromInt(5)) {
		t.Fatalf("unpaid must grow by 8 - 3 = 5 USD, grew by %s", got)
	}

	if _, err := h.state.ReservePayout("sim-hung", decimal.NewFromInt(1), decimal.RequireFromString("0.2"), time.Now()); err == nil {
		t.Fatal("payout without a wallet accepted")
	}
	if err := h.state.SetWallet("sim-hung", "not-an-address"); err == nil {
		t.Fatal("invalid wallet accepted")
	}
	if err := h.state.SetWallet("sim-hung", "0x3996d1e25b279a7e48e2fa831813a61866c66eb7"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.state.ReservePayout("sim-hung", sum.Unpaid.Add(decimal.NewFromInt(1)), decimal.RequireFromString("0.2"), time.Now()); err == nil {
		t.Fatal("payout above the unpaid rebate accepted")
	}
	p, err := h.state.ReservePayout("sim-hung", decimal.NewFromInt(4), decimal.RequireFromString("0.2"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p.Wallet != common.HexToAddress("0x3996d1e25b279a7e48e2fa831813a61866c66eb7").Hex() || p.Wallet == "0x3996d1e25b279a7e48e2fa831813a61866c66eb7" || !p.Net.Equal(decimal.RequireFromString("3.8")) {
		t.Fatalf("payout must use the checksummed wallet and net = gross - fee: %+v", p)
	}
	if _, err := h.state.ReservePayout("sim-hung", decimal.NewFromInt(1), decimal.RequireFromString("0.2"), time.Now()); err == nil {
		t.Fatal("second payout accepted while one is pending")
	}

	// A failed payout releases its amount; a confirmed one counts as paid.
	if _, err := h.state.UpdatePayout(p.ID, time.Now(), func(p *Payout) { p.Status = PayoutFailed }); err != nil {
		t.Fatal(err)
	}
	if s, _ := h.state.RebateSummary("sim-hung"); !s.Unpaid.Equal(sum.Unpaid) {
		t.Fatalf("failed payout must release the rebate: unpaid %s, want %s", s.Unpaid, sum.Unpaid)
	}
	p2, err := h.state.ReservePayout("sim-hung", decimal.NewFromInt(4), decimal.RequireFromString("0.2"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p2.PayoutID == p.PayoutID {
		t.Fatal("each payout needs its own vault payout id")
	}
	h.state.UpdatePayout(p2.ID, time.Now(), func(p *Payout) { p.Status = PayoutConfirmed })
	s, _ := h.state.RebateSummary("sim-hung")
	if !s.Paid.Equal(decimal.NewFromInt(4)) || !s.Unpaid.Equal(sum.Unpaid.Sub(decimal.NewFromInt(4))) || len(s.Payouts) != 2 {
		t.Fatalf("confirmed payout must count as paid: %+v", s)
	}
}

func TestPayableAmountIsCappedByVault(t *testing.T) {
	info := VaultInfo{MaxPayout: decimal.NewFromInt(1000), RemainingDaily: decimal.NewFromInt(300), Available: decimal.NewFromInt(5000)}
	if got := payableAmount(decimal.RequireFromString("1234.5678919"), info); !got.Equal(decimal.NewFromInt(300)) {
		t.Fatalf("daily limit must cap the payout, got %s", got)
	}
	if got := payableAmount(decimal.RequireFromString("12.3456789"), info); !got.Equal(decimal.RequireFromString("12.345678")) {
		t.Fatalf("amount must be truncated to token decimals, got %s", got)
	}
}

func TestPayoutRoutesWithoutVault(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	resp, err := http.Get(h.sim.URL + "/sim/payout")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("payout info: %v %v", err, resp)
	}
	resp.Body.Close()
	resp, err = http.Post(h.sim.URL+"/sim/clients/sim-hung/payouts", "application/json", nil)
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("payout without SIM_PAYOUT_* must be 404, got %v %v", err, resp.StatusCode)
	}
	resp.Body.Close()
	resp, err = http.Get(h.sim.URL + "/sim/clients/nobody/rebate")
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown client must be 404, got %v", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestListPayoutsServesEveryPayout(t *testing.T) {
	h := newHarness(t)
	h.post(t, "/sim/seed", nil)
	if err := h.state.SetWallet("sim-hung", "0x3996d1e25b279a7e48e2fa831813a61866c66eb7"); err != nil {
		t.Fatal(err)
	}
	h.post(t, "/sim/trades", map[string]any{"account_number": accountOf(t, h, "sim-hung"), "lots": "1", "close_time": "2026-10-22T09:00:00Z"})
	p, err := h.state.ReservePayout("sim-hung", decimal.NewFromInt(4), decimal.RequireFromString("0.2"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(h.sim.URL + "/sim/payouts")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("list payouts: %v %v", err, resp)
	}
	defer resp.Body.Close()
	var body struct {
		Payouts []Payout `json:"payouts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Payouts) != 1 || body.Payouts[0].PayoutID != p.PayoutID || body.Payouts[0].Wallet != p.Wallet || !body.Payouts[0].Gross.Equal(p.Gross) {
		t.Fatalf("payouts = %+v, want the reserved %s", body.Payouts, p.PayoutID)
	}
}
