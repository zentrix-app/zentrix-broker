package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

// Broker is the simulated broker back office: it keeps clients, accounts and
// trades, pushes signed webhooks to Zentrix and serves daily statements.
type Broker struct {
	state          *State
	webhookURL     string
	webhookSecret  []byte
	statementToken string
	http           *http.Client
	now            func() time.Time
	market         *Market
	log            *deliveryLog
	sending        sync.Mutex      // one webhook at a time, so events arrive in the order they are sent
	background     sync.WaitGroup  // webhooks still going out after their request was answered
	vault          *vaultClient    // nil unless SIM_PAYOUT_* is set
	adminToken     string          // opens /sim/*; empty closes it
	openControls   bool            // local machine only: /sim/* needs no token
	operators      map[string]bool // lower-case emails that open /sim/* once signed in
	idp            *IdP            // knows who is signed in
	seedEmails     map[string]string
}

// rebatePerLotUSD is what the simulated broker pays per closed lot (spec example).
var rebatePerLotUSD = decimal.NewFromInt(8)

func (b *Broker) Register(mux *http.ServeMux) {
	if b.market == nil {
		b.market = NewMarket(b.now)
	}
	b.deliveries()

	// Pull direction: Zentrix fetches the daily statement.
	mux.HandleFunc("GET /statements", b.statement)
	mux.HandleFunc("GET /health", b.health)

	// Every /sim/ route sits behind the operator check, so a new one cannot be left open.
	controls := http.NewServeMux()
	b.registerControls(controls)
	mux.Handle("/sim/", b.requireOperator(controls))
}

func (b *Broker) registerControls(mux *http.ServeMux) {
	mux.HandleFunc("GET /sim/config", b.getConfig)
	mux.HandleFunc("PUT /sim/config", b.putConfig)
	mux.HandleFunc("GET /sim/webhooks", b.listWebhooks)
	// Terminal: prices, account, positions.
	mux.HandleFunc("GET /sim/quotes", b.quotes)
	mux.HandleFunc("GET /sim/candles", b.candles)
	mux.HandleFunc("GET /sim/accounts/{number}", b.accountView)
	mux.HandleFunc("POST /sim/positions", b.openPosition)
	mux.HandleFunc("POST /sim/positions/{ticket}/close", b.closePositionHandler)
	mux.HandleFunc("POST /sim/trades/{ticket}/resend", b.resendTrade)
	mux.HandleFunc("GET /sim/accounts/{number}/bot", b.getBot)
	mux.HandleFunc("PUT /sim/accounts/{number}/bot", b.putBot)
	mux.HandleFunc("GET /sim/payout", b.payoutInfo)
	mux.HandleFunc("GET /sim/clients/{id}/rebate", b.clientRebate)
	mux.HandleFunc("PUT /sim/clients/{id}/wallet", b.putWallet)
	mux.HandleFunc("POST /sim/clients/{id}/payouts", b.createPayout)

	// Simulator controls.
	mux.HandleFunc("GET /sim/state", b.getState)
	mux.HandleFunc("GET /sim/statements", b.simStatement)
	mux.HandleFunc("POST /sim/seed", b.seed)
	mux.HandleFunc("POST /sim/clients", b.createClient)
	mux.HandleFunc("DELETE /sim/clients/{id}", b.deleteClient)
	mux.HandleFunc("POST /sim/accounts", b.createAccount)
	mux.HandleFunc("POST /sim/accounts/{number}/reset", b.resetAccount)
	mux.HandleFunc("POST /sim/trades", b.createTrades)
	mux.HandleFunc("POST /sim/clawbacks", b.createClawback)
	mux.HandleFunc("POST /sim/push-all", b.pushAll)
	mux.HandleFunc("PUT /sim/balances", b.putBalances)
	mux.HandleFunc("GET /sim/payouts", b.listPayouts)
}

type balancesRequest struct {
	// AccountNumber limits the change to one account; empty sets every account.
	AccountNumber string `json:"account_number"`
	BalanceUSD    string `json:"balance_usd"`
}

// putBalances tops accounts up to a balance; open positions are left as they are.
func (b *Broker) putBalances(w http.ResponseWriter, r *http.Request) {
	var req balancesRequest
	if !decode(w, r, &req) {
		return
	}
	usd := initialBalanceUSD
	if req.BalanceUSD != "" {
		v, err := decimal.NewFromString(req.BalanceUSD)
		if err != nil || v.IsNegative() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "balance_usd must be a non-negative number"})
			return
		}
		usd = v
	}
	accounts, err := b.state.SetBalances(req.AccountNumber, usd)
	if err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"balance_usd": usd, "accounts": accounts})
}

// --- push ---

// PushResult is what Zentrix answered to one webhook.
type PushResult struct {
	Status   int             `json:"status"`
	Response json.RawMessage `json:"response,omitempty"`
	Error    string          `json:"error,omitempty"`
	// Delivered is true when Zentrix took every event of the caller; a 200 also answers events it refused.
	Delivered bool `json:"delivered"`

	refused map[string]string // reason by event id
}

// problem is why Zentrix did not take an event, empty when it did.
func (r PushResult) problem(eventID string) string {
	switch {
	case r.answered():
		return r.refused[eventID]
	case r.Status != 0:
		return fmt.Sprintf("HTTP %d", r.Status)
	default:
		return r.Error
	}
}

// answered is true when Zentrix processed the webhook, even if it refused lines; anything but JSON is not Zentrix.
func (r PushResult) answered() bool { return r.Status == http.StatusOK && r.Response != nil }

// temporary is true when Zentrix was not reached or not able to answer, so the same webhook may work later.
func (r PushResult) temporary() bool {
	return r.Status == 0 || r.Status >= http.StatusInternalServerError
}

// push sends events to Zentrix behind the newest version of every client and account it has yet to take, and stores what
// became of them.
func (b *Broker) push(ctx context.Context, events []brokerv1.WebhookEvent) PushResult {
	b.sending.Lock()
	defer b.sending.Unlock()
	return b.deliver(ctx, events)
}

// eventRank orders a webhook: clients, then their accounts, then trades.
func eventRank(eventType string) int {
	switch eventType {
	case brokerv1.EventClientUpsert:
		return 0
	case brokerv1.EventAccountUpsert:
		return 1
	default:
		return 2
	}
}

// deliver is push with sending held.
func (b *Broker) deliver(ctx context.Context, events []brokerv1.WebhookEvent) PushResult {
	own := map[string]int{}
	key := func(eventType, id string) string { return eventType + " " + id }
	for i, e := range events {
		switch s := subjectOf(e); e.EventType {
		case brokerv1.EventClientUpsert:
			own[key(e.EventType, s.ClientID)] = i
		case brokerv1.EventAccountUpsert:
			own[key(e.EventType, s.AccountNumber)] = i
		}
	}
	waiting := b.state.undeliveredLines()
	var all []brokerv1.WebhookEvent
	add := func(eventType, id string, data any) {
		event := b.event(eventType, data)
		if i, ok := own[key(eventType, id)]; ok {
			events[i] = event
		} else {
			all = append(all, event)
		}
	}
	for _, c := range waiting.clients {
		add(brokerv1.EventClientUpsert, c.ClientID, c)
	}
	for _, a := range waiting.accounts {
		add(brokerv1.EventAccountUpsert, a.AccountNumber, a)
	}
	all = append(all, events...)
	slices.SortStableFunc(all, func(x, y brokerv1.WebhookEvent) int {
		return cmp.Compare(eventRank(x.EventType), eventRank(y.EventType))
	})

	problems := map[string]string{} // by event id
	var res PushResult
	for len(all) > 0 {
		n := len(all)
		if over := n - brokerv1.MaxWebhookEvents; over > 0 {
			n = min(over, brokerv1.MaxWebhookEvents) // the last webhook is a full one
		}
		res = b.sendWebhook(ctx, all[:n])
		if !res.answered() {
			n = len(all) // what is left must not overtake what failed
		}
		if err := b.state.RecordDelivery(all[:n], waiting, res, b.now()); err != nil {
			log.Printf("webhook outcome not saved: %v", err)
		}
		for _, e := range all[:n] {
			problems[e.EventID] = res.problem(e.EventID)
		}
		all = all[n:]
	}
	res.Delivered = true
	for _, e := range events {
		if problem := problems[e.EventID]; problem != "" {
			res.Delivered, res.Error = false, cmp.Or(res.Error, problem)
			break
		}
	}
	return res
}

// sendWebhook signs, sends and logs one webhook.
func (b *Broker) sendWebhook(ctx context.Context, events []brokerv1.WebhookEvent) PushResult {
	ctx = context.WithoutCancel(ctx) // a closed browser tab must not cut it off
	body, err := json.Marshal(brokerv1.WebhookEnvelope{SchemaVersion: brokerv1.SchemaVersion, Events: events})
	if err != nil {
		return PushResult{Error: err.Error()}
	}
	target := b.hookURL()
	types, tickets := describe(events)
	ts, sig := brokerv1.SignNow(b.webhookSecret, body, b.now())
	d := Delivery{
		ID: "wh-" + randomID(8), Time: b.now().UTC(), Source: sourceOf(ctx), URL: target,
		EventTypes: types, Tickets: tickets, Timestamp: ts, Signature: sig, Request: body, RequestRaw: string(body),
	}
	started := time.Now()
	res := b.send(ctx, target, body, ts, sig)
	d.DurationMS = time.Since(started).Milliseconds()
	d.Status, d.Response, d.Error = res.Status, res.Response, res.Error
	d.Outcome = DeliveryOK
	for _, e := range events {
		if problem := res.problem(e.EventID); problem != "" {
			d.Outcome, d.Error = DeliveryFailed, cmp.Or(d.Error, problem)
			break
		}
	}
	b.deliveries().add(d)
	return res
}

func (b *Broker) send(ctx context.Context, target string, body []byte, ts, sig string) PushResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return PushResult{Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(brokerv1.HeaderTimestamp, ts)
	req.Header.Set(brokerv1.HeaderSignature, sig)

	resp, err := b.http.Do(req)
	if err != nil {
		return PushResult{Error: "zentrix unreachable: " + err.Error()}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return PushResult{Error: "zentrix answer cut off: " + err.Error()}
	}
	res := PushResult{Status: resp.StatusCode}
	if json.Valid(raw) {
		res.Response = raw
		var answer struct {
			Data struct {
				Errors []struct {
					Ref    string `json:"ref"`
					Reason string `json:"reason"`
				} `json:"errors"`
			} `json:"data"`
		}
		_ = json.Unmarshal(raw, &answer) // an answer of another shape refuses nothing by name
		res.refused = make(map[string]string, len(answer.Data.Errors))
		for _, e := range answer.Data.Errors {
			res.refused[e.Ref] = cmp.Or(e.Reason, "refused")
		}
	} else {
		res.Error = string(raw)
	}
	return res
}

func (b *Broker) event(eventType string, data any) brokerv1.WebhookEvent {
	raw, _ := json.Marshal(data)
	return brokerv1.WebhookEvent{EventID: "sim-" + randomID(9), EventType: eventType, OccurredAt: b.now().UTC(), Data: raw}
}

// --- controls ---

// noInboxDomain never resolves (RFC 2606); Zentrix sends nothing to .invalid addresses.
const noInboxDomain = "simulated.invalid"

type clientRequest struct {
	ClientID      string `json:"client_id"`
	Email         string `json:"email"`
	EmailVerified *bool  `json:"email_verified"`
	Name          string `json:"name"`
	IsPartner     bool   `json:"is_partner"`
	PartnerCode   string `json:"partner_code"`
	// Tier and ParentClientID place the client in the rebate tree; without a tier an existing client keeps his place.
	Tier           string `json:"tier"`
	ParentClientID string `json:"parent_client_id"`
	// OpenAccount opens a trading account right away (USD or USC).
	OpenAccount string `json:"open_account"`
	Push        *bool  `json:"push"`
}

func (b *Broker) createClient(w http.ResponseWriter, r *http.Request) {
	var req clientRequest
	if !decode(w, r, &req) {
		return
	}
	res, err := b.addClient(withSource(r.Context(), "client"), req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (b *Broker) addClient(ctx context.Context, req clientRequest) (map[string]any, error) {
	if req.ClientID == "" {
		req.ClientID = "sim-" + strings.ToLower(randomID(6))
	}
	if strings.TrimSpace(req.Email) == "" {
		if _, exists := b.state.Client(req.ClientID); exists {
			return nil, fmt.Errorf("email is required")
		}
		// A made-up person: no mail reaches him, so nobody signs in as him.
		req.Email = req.ClientID + "@" + noInboxDomain
	}
	// This API has no auth and the email receives sign-in codes, so it can never be moved to another inbox here.
	email := strings.ToLower(strings.TrimSpace(req.Email))
	var client Client
	if old, exists := b.state.Client(req.ClientID); exists {
		if email != old.Email && email != maskEmail(old.Email) {
			return nil, fmt.Errorf("the email of an existing client cannot be changed")
		}
		client = *old
		email = old.Email
	}
	client.ClientID, client.Email, client.IsPartner, client.PartnerCode = req.ClientID, email, req.IsPartner, req.PartnerCode
	client.EmailVerified = req.EmailVerified == nil || *req.EmailVerified
	client.Name = cmp.Or(req.Name, client.Name, email)

	req.Tier = strings.ToUpper(req.Tier)
	line := client.upsert()
	line.Tier, line.ParentClientID, line.TierSince = req.Tier, req.ParentClientID, nil
	if err := line.Validate(); err != nil {
		return nil, err
	}
	if req.Tier != "" {
		if err := b.state.CheckPlace(client.ClientID, req.Tier, req.ParentClientID); err != nil {
			return nil, err
		}
	}
	if _, err := b.state.UpsertClient(client); err != nil {
		return nil, err
	}
	if req.Tier != "" {
		var err error
		if client, _, err = b.state.PlaceClient(client.ClientID, req.Tier, req.ParentClientID, b.now()); err != nil {
			return nil, err
		}
	}

	events := []brokerv1.WebhookEvent{b.event(brokerv1.EventClientUpsert, client.upsert())}
	out := map[string]any{"client": client.masked()}
	if req.OpenAccount != "" {
		acc, err := b.state.OpenAccount(client.ClientID, brokerv1.PlatformMT5, strings.ToUpper(req.OpenAccount))
		if err != nil {
			return nil, err
		}
		events = append(events, b.event(brokerv1.EventAccountUpsert, acc))
		out["account"] = acc
	}
	if req.Push == nil || *req.Push {
		out["webhook"] = b.push(ctx, events)
	}
	return out, nil
}

type accountRequest struct {
	ClientID string `json:"client_id"`
	Platform string `json:"platform"`
	Currency string `json:"currency"`
	Push     *bool  `json:"push"`
}

func (b *Broker) createAccount(w http.ResponseWriter, r *http.Request) {
	var req accountRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Platform == "" {
		req.Platform = brokerv1.PlatformMT5
	}
	if req.Currency == "" {
		req.Currency = "USD"
	}
	acc, err := b.state.OpenAccount(req.ClientID, strings.ToUpper(req.Platform), strings.ToUpper(req.Currency))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out := map[string]any{"account": acc}
	if req.Push == nil || *req.Push {
		out["webhook"] = b.push(withSource(r.Context(), "account"), []brokerv1.WebhookEvent{b.event(brokerv1.EventAccountUpsert, acc)})
	}
	writeJSON(w, http.StatusOK, out)
}

type tradesRequest struct {
	AccountNumber string `json:"account_number"`
	Count         int    `json:"count"`
	// Lots per trade; random 0.01..5.00 when empty.
	Lots string `json:"lots"`
	// RebatePerLot in USD (default 8, as in the spec); a cent account gets x100 USC.
	RebatePerLot string `json:"rebate_per_lot"`
	// CloseTime of every generated trade (RFC3339); default now. Use a past
	// day to build that day's statement.
	CloseTime string `json:"close_time"`
	Symbol    string `json:"symbol"`
	// DropWebhook stores the trades but does not push them: the next daily
	// statement must make up for it.
	DropWebhook bool `json:"drop_webhook"`
}

func (b *Broker) createTrades(w http.ResponseWriter, r *http.Request) {
	var req tradesRequest
	if !decode(w, r, &req) {
		return
	}
	if !req.DropWebhook {
		// Held from before the trades exist, so sendTrades does not send them as well.
		b.sending.Lock()
		defer b.sending.Unlock()
	}
	trades, err := b.generateTrades(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out := map[string]any{}
	events := make([]brokerv1.WebhookEvent, 0, len(trades))
	for _, t := range trades {
		events = append(events, b.event(brokerv1.EventTradeClosed, t.TradeLine))
	}
	if req.DropWebhook {
		b.recordDropped(r.Context(), events)
	} else {
		out["webhook"] = b.deliver(withSource(r.Context(), "trades"), events)
	}
	for i, t := range trades {
		trades[i], _ = b.state.Trade(t.Ticket)
	}
	out["trades"] = trades
	writeJSON(w, http.StatusOK, out)
}

// --- terminal ---

func (b *Broker) quotes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, b.market.Quotes())
}

func (b *Broker) candles(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	bars, err := b.market.Candles(r.URL.Query().Get("symbol"), r.URL.Query().Get("tf"), limit)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, bars)
}

func (b *Broker) accountView(w http.ResponseWriter, r *http.Request) {
	v, err := b.state.AccountView(r.PathValue("number"), b.market.Quote)
	if err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (b *Broker) openPosition(w http.ResponseWriter, r *http.Request) {
	var req OrderRequest
	if !decode(w, r, &req) {
		return
	}
	b.placeOrder(w, req)
}

func (b *Broker) placeOrder(w http.ResponseWriter, req OrderRequest) {
	req.Symbol, req.Side = strings.ToUpper(req.Symbol), strings.ToUpper(req.Side)
	pos, err := b.state.OpenPosition(req, b.market.Quote, b.now())
	if err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"position": pos})
}

type closeRequest struct {
	// DropWebhook closes without pushing TRADE_CLOSED: the daily statement must make up for it.
	DropWebhook bool `json:"drop_webhook"`
}

func (b *Broker) closePositionHandler(w http.ResponseWriter, r *http.Request) {
	var req closeRequest
	if !decode(w, r, &req) {
		return
	}
	trade, err := b.closePosition(r.Context(), r.PathValue("ticket"), CloseManual, req.DropWebhook)
	if err != nil {
		writeTradingError(w, err)
		return
	}
	if !req.DropWebhook {
		b.sendTrades(r.Context())
		trade, _ = b.state.Trade(trade.Ticket)
	}
	writeJSON(w, http.StatusOK, map[string]any{"trade": trade})
}

// closePosition books the trade. Its webhook waits for sendTrades, or is never sent when drop is set.
func (b *Broker) closePosition(ctx context.Context, ticket, reason string, drop bool) (*Trade, error) {
	var symbol string
	for _, p := range b.state.OpenPositions() {
		if p.Ticket == ticket {
			symbol = p.Symbol
		}
	}
	q, _ := b.market.Quote(symbol)
	webhook := WebhookPending
	if drop {
		webhook = WebhookDropped
	}
	trade, err := b.state.ClosePosition(ticket, q, reason, webhook, rebatePerLotUSD, b.now())
	if err != nil {
		return nil, err
	}
	if drop {
		b.recordDropped(withSource(ctx, closeSource(reason)), []brokerv1.WebhookEvent{b.event(brokerv1.EventTradeClosed, trade.TradeLine)})
	}
	return trade, nil
}

// sendTrades sends the closed trades that wait for their webhook as one webhook, in the order they were closed.
func (b *Broker) sendTrades(ctx context.Context) {
	b.sending.Lock()
	defer b.sending.Unlock()
	trades := b.state.PendingTrades(b.now(), brokerv1.MaxWebhookEvents)
	if len(trades) == 0 {
		return
	}
	source := closeSource(trades[0].CloseReason)
	events := make([]brokerv1.WebhookEvent, len(trades))
	for i, t := range trades {
		events[i] = b.event(brokerv1.EventTradeClosed, t.TradeLine)
		if closeSource(t.CloseReason) != source {
			source = "close"
		}
	}
	b.deliver(withSource(ctx, source), events)
}

// sendWaitingTrades runs apart from the price loop, which a slow Zentrix must not stop.
func (b *Broker) sendWaitingTrades(ctx context.Context) {
	t := time.NewTicker(marketStep)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			b.sendTrades(ctx)
		}
	}
}

func (b *Broker) resendTrade(w http.ResponseWriter, r *http.Request) {
	trade, ok := b.state.Trade(r.PathValue("ticket"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown ticket", "code": "UNKNOWN_TICKET"})
		return
	}
	res := b.push(withSource(r.Context(), "resend"), []brokerv1.WebhookEvent{b.event(brokerv1.EventTradeClosed, trade.TradeLine)})
	trade, _ = b.state.Trade(trade.Ticket)
	writeJSON(w, http.StatusOK, map[string]any{"trade": trade, "webhook": res})
}

// Run steps the market, closes positions whose SL or TP was hit and runs auto-trade bots.
func (b *Broker) Run(ctx context.Context) {
	go b.sendWaitingTrades(ctx)
	t := time.NewTicker(marketStep)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			b.market.Step()
			b.checkStops(ctx)
			b.runBots(ctx)
		}
	}
}

func (b *Broker) checkStops(ctx context.Context) {
	for _, p := range b.state.OpenPositions() {
		q, ok := b.market.Quote(p.Symbol)
		if !ok {
			continue
		}
		price, hitSL, hitTP := q.Bid, false, false
		if p.Side == SideBuy {
			hitSL = p.SL != nil && price.LessThanOrEqual(*p.SL)
			hitTP = p.TP != nil && price.GreaterThanOrEqual(*p.TP)
		} else {
			price = q.Ask
			hitSL = p.SL != nil && price.GreaterThanOrEqual(*p.SL)
			hitTP = p.TP != nil && price.LessThanOrEqual(*p.TP)
		}
		reason := ""
		switch {
		case hitSL:
			reason = CloseSL
		case hitTP:
			reason = CloseTP
		default:
			continue
		}
		if _, err := b.closePosition(ctx, p.Ticket, reason, false); err != nil {
			log.Printf("auto-close %s (%s): %v", p.Ticket, reason, err)
		}
	}
}

func writeTradingError(w http.ResponseWriter, err error) {
	var te *TradingError
	if errors.As(err, &te) {
		status := http.StatusBadRequest
		if te.Code == "UNKNOWN_ACCOUNT" || te.Code == "UNKNOWN_POSITION" || te.Code == "UNKNOWN_CLIENT" {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": te.Msg, "code": te.Code})
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

func (b *Broker) generateTrades(req tradesRequest) ([]*Trade, error) {
	acc, ok := b.state.Account(req.AccountNumber)
	if !ok {
		return nil, fmt.Errorf("unknown account %q", req.AccountNumber)
	}
	if req.Count <= 0 {
		req.Count = 1
	}
	if req.Count > brokerv1.MaxWebhookEvents {
		return nil, fmt.Errorf("count must be at most %d", brokerv1.MaxWebhookEvents)
	}
	perLot := decimal.NewFromInt(8)
	if req.RebatePerLot != "" {
		v, err := decimal.NewFromString(req.RebatePerLot)
		if err != nil {
			return nil, fmt.Errorf("invalid rebate_per_lot")
		}
		perLot = v
	}
	if acc.Currency == "USC" {
		perLot = perLot.Mul(decimal.NewFromInt(100))
	}
	closeTime := b.now().UTC()
	if req.CloseTime != "" {
		t, err := time.Parse(time.RFC3339, req.CloseTime)
		if err != nil {
			return nil, fmt.Errorf("close_time must be RFC3339")
		}
		closeTime = t.UTC()
	}
	symbol := req.Symbol
	if symbol == "" {
		symbol = "XAUUSD"
	}

	webhook := WebhookPending
	if req.DropWebhook {
		webhook = WebhookDropped
	}
	out := make([]*Trade, 0, req.Count)
	for range req.Count {
		lots := decimal.New(int64(rand.IntN(500)+1), -2) // 0.01..5.00
		if req.Lots != "" {
			v, err := decimal.NewFromString(req.Lots)
			if err != nil {
				return nil, fmt.Errorf("invalid lots")
			}
			lots = v
		}
		open := closeTime.Add(-time.Duration(rand.IntN(240)+1) * time.Minute)
		t, err := b.state.AddTrade(brokerv1.TradeLine{
			AccountNumber: acc.AccountNumber, Symbol: symbol, Lots: lots,
			OpenTime: &open, CloseTime: closeTime,
			RebateAmount: lots.Mul(perLot).Truncate(6), RebateCurrency: acc.Currency,
		}, webhook)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

type clawbackRequest struct {
	Ticket string `json:"ticket"`
	// Amount in the account currency; default: the whole rebate still left.
	Amount string `json:"amount"`
	Reason string `json:"reason"`
	// StatementDate the recall is settled on (YYYY-MM-DD); default today UTC.
	StatementDate string `json:"statement_date"`
}

func (b *Broker) createClawback(w http.ResponseWriter, r *http.Request) {
	var req clawbackRequest
	if !decode(w, r, &req) {
		return
	}
	trade, ok := b.state.Trade(req.Ticket)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown ticket"})
		return
	}
	amount := trade.RebateAmount.Sub(b.state.Recalled(req.Ticket))
	if req.Amount != "" {
		v, err := decimal.NewFromString(req.Amount)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid amount"})
			return
		}
		amount = v
	}
	if req.Reason == "" {
		req.Reason = "SCALPING"
	}
	today := b.now().UTC().Format(time.DateOnly)
	req.StatementDate = cmp.Or(req.StatementDate, today)
	if _, err := time.Parse(time.DateOnly, req.StatementDate); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "statement_date must be a date as YYYY-MM-DD", "code": "INVALID_DATE"})
		return
	}
	if req.StatementDate < today {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "statement_date must not be before today (UTC): Zentrix has read that statement", "code": "PAST_DATE"})
		return
	}
	cb, err := b.state.AddClawback(req.Ticket, amount, strings.ToUpper(req.Reason), req.StatementDate)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"clawback": cb,
		"note":     "clawbacks are settled on the daily statement of " + cb.StatementDate + "; pull or upload it to apply",
	})
}

// pushAll re-sends every client, account and trade (idempotent on the
// Zentrix side), e.g. after Zentrix was down.
func (b *Broker) pushAll(w http.ResponseWriter, r *http.Request) {
	st, err := b.state.Statement(b.now().UTC().Format(time.DateOnly))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	var events []brokerv1.WebhookEvent
	for _, c := range st.Clients {
		events = append(events, b.event(brokerv1.EventClientUpsert, c))
	}
	for _, a := range st.Accounts {
		events = append(events, b.event(brokerv1.EventAccountUpsert, a))
	}
	b.state.mu.Lock()
	for _, t := range b.state.Trades {
		events = append(events, b.event(brokerv1.EventTradeClosed, t.TradeLine))
	}
	b.state.mu.Unlock()

	var results []PushResult
	for start := 0; start < len(events); start += brokerv1.MaxWebhookEvents {
		end := min(start+brokerv1.MaxWebhookEvents, len(events))
		results = append(results, b.push(withSource(r.Context(), "push-all"), events[start:end]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": len(events), "webhooks": results})
}

// seedPeople is the spec's example, each with a USD account: sim-minh is an F0, sim-lan an F1 under him, sim-hung and
// sim-mai are F2 under her.
var seedPeople = []clientRequest{
	{ClientID: "sim-minh", Email: "minh@example.com", Name: "Minh", IsPartner: true, PartnerCode: "P-MINH", Tier: brokerv1.TierF0, OpenAccount: "USD"},
	{ClientID: "sim-lan", Email: "lan@example.com", Name: "Lan", Tier: brokerv1.TierF1, ParentClientID: "sim-minh", OpenAccount: "USD"},
	{ClientID: "sim-hung", Email: "hung@example.com", Name: "Hung", Tier: brokerv1.TierF2, ParentClientID: "sim-lan", OpenAccount: "USD"},
	{ClientID: "sim-mai", Email: "mai@example.com", Name: "Mai", Tier: brokerv1.TierF2, ParentClientID: "sim-lan", OpenAccount: "USD"},
}

// parseSeedEmails reads SIM_SEED_EMAILS, "sim-minh=a@b.c,sim-lan=d@e.f": real inboxes stay out of the code.
func parseSeedEmails(raw string) (map[string]string, error) {
	emails := map[string]string{}
	if strings.TrimSpace(raw) == "" {
		return emails, nil
	}
	for _, pair := range strings.Split(raw, ",") {
		id, email, _ := strings.Cut(strings.TrimSpace(pair), "=")
		if !slices.ContainsFunc(seedPeople, func(p clientRequest) bool { return p.ClientID == id }) {
			return nil, fmt.Errorf("SIM_SEED_EMAILS: unknown client %q", id)
		}
		if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
			return nil, fmt.Errorf("SIM_SEED_EMAILS: invalid email for %s", id)
		}
		emails[id] = email
	}
	return emails, nil
}

// seed creates seedPeople with the emails of SIM_SEED_EMAILS, so sign-in codes reach a real inbox.
// Seeding again moves an existing client only to an email set there, and places one who has no tier yet.
func (b *Broker) seed(w http.ResponseWriter, r *http.Request) {
	var out []map[string]any
	updated := []string{}
	for _, p := range seedPeople {
		email, custom := b.seedEmails[p.ClientID]
		if custom {
			p.Email = email
		}
		if old, exists := b.state.Client(p.ClientID); exists {
			moveEmail := custom && old.Email != email
			if !moveEmail && old.Tier != "" {
				continue
			}
			var err error
			if moveEmail {
				old.Email = email
				_, err = b.state.UpsertClient(*old)
			}
			if err == nil && old.Tier == "" {
				var c Client
				if c, _, err = b.state.PlaceClient(p.ClientID, p.Tier, p.ParentClientID, b.now()); err == nil {
					b.push(withSource(r.Context(), "seed"), []brokerv1.WebhookEvent{b.event(brokerv1.EventClientUpsert, c.upsert())})
				}
			}
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			updated = append(updated, p.ClientID)
			continue
		}
		res, err := b.addClient(withSource(r.Context(), "seed"), p)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"created": out, "updated": updated})
}

func (b *Broker) getState(w http.ResponseWriter, _ *http.Request) {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	raw, err := json.Marshal(b.state)
	var out map[string]json.RawMessage
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	delete(out, "sessions")
	// Never hand out full inbox addresses.
	clients := map[string]Client{}
	for id, c := range b.state.Clients {
		clients[id] = c.masked()
	}
	if err == nil {
		out["clients"], err = json.Marshal(clients)
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (c Client) masked() Client {
	c.Email = maskEmail(c.Email)
	return c
}

func maskEmail(email string) string {
	local, domain, ok := strings.Cut(email, "@")
	if !ok || len(local) < 3 {
		return "***@" + domain
	}
	return local[:1] + "***" + local[len(local)-1:] + "@" + domain
}

func (b *Broker) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"service": "broker-sim", "status": "UP"})
}

// --- pull ---

func (b *Broker) statement(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(token), []byte(b.statementToken)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid token"})
		return
	}
	b.writeStatement(w, r)
}

func (b *Broker) simStatement(w http.ResponseWriter, r *http.Request) {
	b.writeStatement(w, r)
}

func (b *Broker) writeStatement(w http.ResponseWriter, r *http.Request) {
	st, err := b.state.Statement(r.URL.Query().Get("date"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return false
	}
	return true
}
