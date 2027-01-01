package main

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

const (
	memberMaxAccounts = 5
	// memberTrades is how many closed trades the terminal of a customer loads.
	memberTrades = 500
	// memberBotInterval keeps a customer's bot from filling the trade history.
	memberBotInterval = 10
)

// RegisterMember serves the terminal of a signed-in customer under /my/. It has the paths of /sim/ that he needs, each
// limited to his own accounts.
func (b *Broker) RegisterMember(mux *http.ServeMux, idp *IdP) {
	my := http.NewServeMux()
	my.HandleFunc("GET /my/state", b.memberState)
	my.HandleFunc("GET /my/quotes", b.quotes)
	my.HandleFunc("GET /my/candles", b.candles)
	my.HandleFunc("POST /my/accounts", b.memberOpensAccount)
	my.HandleFunc("GET /my/accounts/{number}", b.ownAccount(b.memberAccount))
	my.HandleFunc("PUT /my/accounts/{number}/bot", b.ownAccount(b.memberBot))
	my.HandleFunc("POST /my/positions", b.memberOrder)
	my.HandleFunc("POST /my/positions/{ticket}/close", b.memberCloses)
	mux.Handle("/my/", idp.sameSite(idp.requireMember(my)))
}

func (b *Broker) owns(r *http.Request, number string) bool {
	acc, ok := b.state.Account(number)
	return ok && acc.ClientID == memberOf(r).ClientID
}

// ownAccount answers for somebody else's account as for one that does not exist.
func (b *Broker) ownAccount(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if number := r.PathValue("number"); !b.owns(r, number) {
			writeTradingError(w, tradingErr("UNKNOWN_ACCOUNT", "unknown account %q", number))
			return
		}
		next(w, r)
	}
}

// memberBotView is a bot without the rebate of its trades.
type memberBotView struct {
	BotConfig
	Rebate *decimal.Decimal `json:"rebate,omitempty"` // hides the one of BotConfig; never set
}

type memberAccountView struct {
	*AccountView
	Bot memberBotView `json:"bot"`
}

func (b *Broker) memberAccount(w http.ResponseWriter, r *http.Request) {
	v, err := b.state.AccountView(r.PathValue("number"), b.market.Quote)
	if err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, memberAccountView{AccountView: v, Bot: memberBotView{BotConfig: v.Bot}})
}

func (b *Broker) memberOrder(w http.ResponseWriter, r *http.Request) {
	var req OrderRequest
	if !decode(w, r, &req) {
		return
	}
	if !b.owns(r, req.AccountNumber) {
		writeTradingError(w, tradingErr("UNKNOWN_ACCOUNT", "unknown account %q", req.AccountNumber))
		return
	}
	b.placeOrder(w, req)
}

func (b *Broker) memberCloses(w http.ResponseWriter, r *http.Request) {
	ticket := r.PathValue("ticket")
	if !slices.ContainsFunc(b.state.OpenPositions(), func(p Position) bool { return p.Ticket == ticket && b.owns(r, p.AccountNumber) }) {
		writeTradingError(w, tradingErr("UNKNOWN_POSITION", "position %s is not open", ticket))
		return
	}
	trade, err := b.closePosition(r.Context(), ticket, CloseManual, false)
	if err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trade": trade.forMember()})
}

func (b *Broker) memberBot(w http.ResponseWriter, r *http.Request) {
	var req botRequest
	if !decode(w, r, &req) {
		return
	}
	req.DropRate = 0
	if req.Enabled && req.IntervalSec < memberBotInterval {
		writeTradingError(w, tradingErr("INVALID_BOT", "interval_sec must be at least %d", memberBotInterval))
		return
	}
	cfg, err := b.saveBot(r.PathValue("number"), req)
	if err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bot": memberBotView{BotConfig: cfg}})
}

type memberAccountRequest struct {
	Platform string `json:"platform"`
	Currency string `json:"currency"`
}

func (b *Broker) memberOpensAccount(w http.ResponseWriter, r *http.Request) {
	var req memberAccountRequest
	if !decode(w, r, &req) {
		return
	}
	acc, err := b.state.OpenOwnAccount(memberOf(r).ClientID, strings.ToUpper(req.Platform), strings.ToUpper(req.Currency), b.now())
	if err != nil {
		writeTradingError(w, err)
		return
	}
	events := []brokerv1.WebhookEvent{b.event(brokerv1.EventAccountUpsert, acc)}
	b.background.Go(func() { b.push(withSource(context.Background(), "account"), events) })
	writeJSON(w, http.StatusOK, map[string]any{"account": acc})
}

func (b *Broker) memberState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, b.state.MemberView(memberOf(r)))
}
