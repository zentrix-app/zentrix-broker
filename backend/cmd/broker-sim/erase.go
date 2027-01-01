package main

import (
	"cmp"
	"context"
	"encoding/json"
	"log"
	"net/http"

	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

// deleteClient removes a client from Zentrix and then from here, with everything he has.
func (b *Broker) deleteClient(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b.erase(w, r, brokerv1.PurgeRequest{ClientID: id}, func(check bool) error { return b.state.DeleteClient(id, check) })
}

// resetAccount makes an account look newly opened; its trades disappear from Zentrix too.
func (b *Broker) resetAccount(w http.ResponseWriter, r *http.Request) {
	number := r.PathValue("number")
	b.erase(w, r, brokerv1.PurgeRequest{AccountNumber: number}, func(check bool) error { return b.state.ResetAccount(number, check) })
}

// erase asks Zentrix first, so a refusal leaves both sides as they were; when saving here fails, running it again is safe.
func (b *Broker) erase(w http.ResponseWriter, r *http.Request, req brokerv1.PurgeRequest, local func(checkOnly bool) error) {
	b.sending.Lock() // no webhook may bring the data back in between
	defer b.sending.Unlock()
	if err := local(true); err != nil {
		writeTradingError(w, err)
		return
	}
	if code, reason := b.purge(r.Context(), req); code != "" {
		log.Printf("zentrix refused to delete %s%s: %s %s", req.ClientID, req.AccountNumber, code, reason)
		writeJSON(w, http.StatusConflict, map[string]string{"error": reason, "code": code})
		return
	}
	if err := local(false); err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"done": true})
}

// purge returns why Zentrix did not delete the data, or an empty code.
func (b *Broker) purge(ctx context.Context, req brokerv1.PurgeRequest) (code, reason string) {
	req.SchemaVersion = brokerv1.SchemaVersion
	body, err := json.Marshal(req)
	if err != nil {
		return "ZENTRIX_UNAVAILABLE", err.Error()
	}
	ts, sig := brokerv1.SignNow(b.webhookSecret, body, b.now())
	res := b.send(context.WithoutCancel(ctx), b.hookURL()+"/purge", body, ts, sig)
	if res.answered() {
		return "", ""
	}
	var answer struct {
		Message string `json:"message"`
		Data    struct {
			Code string `json:"code"`
		} `json:"data"`
	}
	_ = json.Unmarshal(res.Response, &answer) // another shape has no code
	return cmp.Or(answer.Data.Code, "ZENTRIX_UNAVAILABLE"), cmp.Or(answer.Message, res.problem(""), "zentrix did not answer")
}

// paid refuses to forget a client whose rebate went, or is going, out on chain: vault-watchdog compares the payouts with
// the chain. Needs mu.
func (s *State) paid(clientID string) error {
	for _, p := range s.Payouts {
		if p.ClientID == clientID && p.Status != PayoutFailed {
			return tradingErr("HAS_PAYOUT", "rebate of %s was already paid on chain", clientID)
		}
	}
	return nil
}

// DeleteClient forgets a client, his accounts and sessions; checkOnly only tells whether it may.
func (s *State) DeleteClient(id string, checkOnly bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.Clients[id]; !ok {
		return tradingErr("UNKNOWN_CLIENT", "unknown client %q", id)
	}
	for _, c := range s.Clients {
		if c.ParentClientID == id {
			return tradingErr(brokerv1.PurgeHasDownline, "%s still stands under %s", c.ClientID, id)
		}
	}
	if err := s.paid(id); err != nil || checkOnly {
		return err
	}
	for number, acc := range s.Accounts {
		if acc.ClientID != id {
			continue
		}
		s.forgetTrading(number)
		delete(s.Balances, number)
		delete(s.UndeliveredAccounts, number)
		delete(s.Accounts, number)
	}
	for key, session := range s.Sessions {
		if session.ClientID == id {
			delete(s.Sessions, key)
		}
	}
	s.Payouts = without(s.Payouts, func(p *Payout) bool { return p.ClientID == id })
	delete(s.Undelivered, id)
	delete(s.Clients, id)
	return s.save()
}

// ResetAccount forgets what an account traded and gives it the opening balance; checkOnly only tells whether it may.
func (s *State) ResetAccount(number string, checkOnly bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.Accounts[number]
	if !ok {
		return tradingErr("UNKNOWN_ACCOUNT", "account %s not found", number)
	}
	if err := s.paid(acc.ClientID); err != nil || checkOnly {
		return err
	}
	s.forgetTrading(number)
	s.Balances[number] = initialBalance(acc.Currency)
	return s.save()
}

// forgetTrading needs mu.
func (s *State) forgetTrading(number string) {
	s.Trades = without(s.Trades, func(t *Trade) bool { return t.AccountNumber == number })
	s.Clawbacks = without(s.Clawbacks, func(c *Clawback) bool { return c.AccountNumber == number })
	s.Positions = without(s.Positions, func(p *Position) bool { return p.AccountNumber == number })
	delete(s.Bots, number)
}

// without copies, so a slice somebody still reads is not changed under him.
func without[T any](all []T, gone func(T) bool) []T {
	kept := make([]T, 0, len(all))
	for _, v := range all {
		if !gone(v) {
			kept = append(kept, v)
		}
	}
	return kept
}
