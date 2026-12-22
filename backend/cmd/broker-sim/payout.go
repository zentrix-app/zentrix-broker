package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

// Payout statuses: PENDING until the vault tx is mined or its deadline passes.
const (
	PayoutPending   = "PENDING"
	PayoutConfirmed = "CONFIRMED"
	PayoutFailed    = "FAILED"
)

const (
	// payoutDeadline bounds how long a signed payout tx stays valid.
	payoutDeadline = 10 * time.Minute
	// payoutWatchEvery is how often pending payouts are checked on chain.
	payoutWatchEvery = 3 * time.Second
	// payoutRPCTimeout bounds one chain call made for the UI.
	payoutRPCTimeout = 20 * time.Second
)

// Payout is one rebate payment from the testnet vault to a client's wallet, in USD.
type Payout struct {
	ID        string          `json:"id"`
	ClientID  string          `json:"client_id"`
	Wallet    string          `json:"wallet"`
	PayoutID  string          `json:"payout_id"` // bytes32 sent to the vault
	Gross     decimal.Decimal `json:"gross"`
	Fee       decimal.Decimal `json:"fee"`
	Net       decimal.Decimal `json:"net"`
	Status    string          `json:"status"`
	TxHash    string          `json:"tx_hash,omitempty"`
	Block     int64           `json:"block,omitempty"`
	Error     string          `json:"error,omitempty"`
	Deadline  time.Time       `json:"deadline"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// RebateSummary is a client's rebate ledger in USD across all of its accounts.
type RebateSummary struct {
	ClientID string          `json:"client_id"`
	Wallet   string          `json:"wallet"`
	Earned   decimal.Decimal `json:"earned"`
	Recalled decimal.Decimal `json:"recalled"`
	Paid     decimal.Decimal `json:"paid"`
	Pending  decimal.Decimal `json:"pending"`
	Unpaid   decimal.Decimal `json:"unpaid"`
	Payouts  []Payout        `json:"payouts"`
}

// SetWallet stores the BSC address a client's rebate is paid to; empty clears it.
func (s *State) SetWallet(clientID, wallet string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.Clients[clientID]
	if !ok {
		return tradingErr("UNKNOWN_CLIENT", "unknown client %q", clientID)
	}
	if wallet != "" && !common.IsHexAddress(wallet) {
		return tradingErr("INVALID_WALLET", "%q is not a BSC address", wallet)
	}
	if wallet != "" {
		wallet = common.HexToAddress(wallet).Hex()
	}
	c.Wallet = wallet
	return s.save()
}

func (s *State) RebateSummary(clientID string) (*RebateSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.Clients[clientID]
	if !ok {
		return nil, tradingErr("UNKNOWN_CLIENT", "unknown client %q", clientID)
	}
	sum := s.rebateSummary(c)
	return &sum, nil
}

func (s *State) rebateSummary(c *Client) RebateSummary {
	sum := RebateSummary{ClientID: c.ClientID, Wallet: c.Wallet, Payouts: []Payout{}}
	owns := func(account string) bool {
		a, ok := s.Accounts[account]
		return ok && a.ClientID == c.ClientID
	}
	for _, t := range s.Trades {
		if owns(t.AccountNumber) {
			sum.Earned = sum.Earned.Add(brokerv1.ToUsd(t.RebateAmount, t.RebateCurrency))
		}
	}
	for _, cb := range s.Clawbacks {
		if owns(cb.AccountNumber) {
			sum.Recalled = sum.Recalled.Add(brokerv1.ToUsd(cb.Amount, cb.Currency))
		}
	}
	for i := len(s.Payouts) - 1; i >= 0; i-- {
		p := s.Payouts[i]
		if p.ClientID != c.ClientID {
			continue
		}
		switch p.Status {
		case PayoutConfirmed:
			sum.Paid = sum.Paid.Add(p.Gross)
		case PayoutPending:
			sum.Pending = sum.Pending.Add(p.Gross)
		}
		sum.Payouts = append(sum.Payouts, *p)
	}
	sum.Unpaid = decimal.Max(decimal.Zero, sum.Earned.Sub(sum.Recalled).Sub(sum.Paid).Sub(sum.Pending))
	return sum
}

// ReservePayout records a PENDING payout of gross, so the same rebate cannot be paid twice.
func (s *State) ReservePayout(clientID string, gross, fee decimal.Decimal, now time.Time) (*Payout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.Clients[clientID]
	if !ok {
		return nil, tradingErr("UNKNOWN_CLIENT", "unknown client %q", clientID)
	}
	if c.Wallet == "" {
		return nil, tradingErr("NO_WALLET", "client %s has no wallet address", clientID)
	}
	sum := s.rebateSummary(c)
	if sum.Pending.IsPositive() {
		return nil, tradingErr("PAYOUT_PENDING", "a payout for %s is still pending", clientID)
	}
	if gross.GreaterThan(sum.Unpaid) {
		return nil, tradingErr("NOT_ENOUGH_REBATE", "unpaid rebate is %s USD, asked %s", sum.Unpaid, gross)
	}
	s.NextPayout++
	id := fmt.Sprintf("PO-%06d", s.NextPayout)
	p := &Payout{ID: id, ClientID: clientID, Wallet: c.Wallet,
		PayoutID: crypto.Keccak256Hash([]byte("zentrix-sim-payout:" + id + ":" + now.UTC().Format(time.RFC3339Nano))).Hex(),
		Gross:    gross, Fee: fee, Net: gross.Sub(fee), Status: PayoutPending,
		Deadline: now.Add(payoutDeadline), CreatedAt: now, UpdatedAt: now}
	s.Payouts = append(s.Payouts, p)
	return p, s.save()
}

// UpdatePayout applies fn to payout id and saves.
func (s *State) UpdatePayout(id string, now time.Time, fn func(*Payout)) (*Payout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.Payouts {
		if p.ID == id {
			fn(p)
			p.UpdatedAt = now
			cp := *p
			return &cp, s.save()
		}
	}
	return nil, fmt.Errorf("unknown payout %q", id)
}

// AllPayouts lists every payout ever reserved, oldest first; the vault watchdog reconciles against it.
func (s *State) AllPayouts() []Payout {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Payout, 0, len(s.Payouts))
	for _, p := range s.Payouts {
		out = append(out, *p)
	}
	return out
}

func (s *State) PendingPayouts() []Payout {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Payout
	for _, p := range s.Payouts {
		if p.Status == PayoutPending {
			out = append(out, *p)
		}
	}
	return out
}

func (b *Broker) payoutInfo(w http.ResponseWriter, r *http.Request) {
	if b.vault == nil {
		writeJSON(w, http.StatusOK, VaultInfo{Enabled: false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), payoutRPCTimeout)
	defer cancel()
	writeJSON(w, http.StatusOK, b.vault.Info(ctx))
}

func (b *Broker) listPayouts(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"payouts": b.state.AllPayouts()})
}

func (b *Broker) clientRebate(w http.ResponseWriter, r *http.Request) {
	sum, err := b.state.RebateSummary(r.PathValue("id"))
	if err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (b *Broker) putWallet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Wallet string `json:"wallet"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if err := b.state.SetWallet(id, strings.TrimSpace(req.Wallet)); err != nil {
		writeTradingError(w, err)
		return
	}
	sum, err := b.state.RebateSummary(id)
	if err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

// createPayout pays the client's unpaid rebate, capped by what the vault allows now.
func (b *Broker) createPayout(w http.ResponseWriter, r *http.Request) {
	if b.vault == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "rebate payout is not configured (SIM_PAYOUT_*)", "code": "PAYOUT_DISABLED"})
		return
	}
	id := r.PathValue("id")
	sum, err := b.state.RebateSummary(id)
	if err != nil {
		writeTradingError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), payoutRPCTimeout)
	defer cancel()
	info := b.vault.Info(ctx)
	if info.Error != "" {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "vault: " + info.Error, "code": "VAULT_UNREACHABLE"})
		return
	}
	gross := payableAmount(sum.Unpaid, info)
	if !gross.GreaterThan(info.Fee) {
		writeTradingError(w, tradingErr("NOTHING_TO_PAY", "payable now is %s USD, it must exceed the %s USD fee", gross.StringFixed(2), info.Fee))
		return
	}
	now := b.now()
	p, err := b.state.ReservePayout(id, gross, info.Fee, now)
	if err != nil {
		writeTradingError(w, err)
		return
	}
	hash, err := b.vault.Pay(ctx, common.HexToHash(p.PayoutID), common.HexToAddress(p.Wallet), p.Gross, p.Deadline)
	if err != nil {
		// Pay fails before broadcast or with an outcome the watcher still resolves through isPaid.
		failed, _ := b.state.UpdatePayout(p.ID, b.now(), func(p *Payout) {
			if strings.HasPrefix(err.Error(), "broadcast:") {
				p.Error = err.Error()
				return
			}
			p.Status, p.Error = PayoutFailed, err.Error()
		})
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "code": "PAYOUT_FAILED", "payout": failed})
		return
	}
	sent, err := b.state.UpdatePayout(p.ID, b.now(), func(p *Payout) { p.TxHash = hash.Hex() })
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, sent)
}

// payableAmount is the unpaid rebate capped by the vault's per-payout, daily and funding limits.
func payableAmount(unpaid decimal.Decimal, info VaultInfo) decimal.Decimal {
	return decimal.Min(unpaid, info.MaxPayout, info.RemainingDaily, info.Available).Truncate(6)
}

// watchPayouts settles pending payouts from their receipt, or from isPaid once the deadline passed.
func (b *Broker) watchPayouts(ctx context.Context) {
	if b.vault == nil {
		return
	}
	t := time.NewTicker(payoutWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, p := range b.state.PendingPayouts() {
				b.settlePayout(ctx, p)
			}
		}
	}
}

func (b *Broker) settlePayout(ctx context.Context, p Payout) {
	ctx, cancel := context.WithTimeout(ctx, payoutRPCTimeout)
	defer cancel()
	if p.TxHash != "" {
		found, ok, block, err := b.vault.Receipt(ctx, common.HexToHash(p.TxHash))
		if err != nil || !found {
			if err != nil || b.now().Before(p.Deadline.Add(time.Minute)) {
				return
			}
		} else {
			b.finishPayout(p.ID, ok, block, "transaction reverted")
			return
		}
	}
	if b.now().Before(p.Deadline.Add(time.Minute)) {
		return
	}
	// Past the deadline the tx can no longer be mined, so isPaid is final.
	paid, err := b.vault.IsPaid(ctx, common.HexToHash(p.PayoutID))
	if err != nil {
		return
	}
	b.finishPayout(p.ID, paid, 0, "not mined before the deadline")
}

func (b *Broker) finishPayout(id string, ok bool, block int64, failure string) {
	_, err := b.state.UpdatePayout(id, b.now(), func(p *Payout) {
		p.Block = block
		if ok {
			p.Status, p.Error = PayoutConfirmed, ""
			return
		}
		p.Status, p.Error = PayoutFailed, failure
	})
	if err != nil {
		log.Printf("payout %s: %v", id, err)
	}
}
