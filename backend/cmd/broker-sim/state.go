package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

// Client is a broker customer: an SSO identity (sub = client_id) that may own
// trading accounts and may be a partner (IB).
type Client struct {
	ClientID      string `json:"client_id"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	IsPartner     bool   `json:"is_partner"`
	PartnerCode   string `json:"partner_code,omitempty"`
	Wallet        string `json:"wallet,omitempty"` // BSC address the rebate is paid to
	// Place in the rebate tree; empty until the operator sets it. See PlaceClient.
	Tier           string     `json:"tier,omitempty"`
	ParentClientID string     `json:"parent_client_id,omitempty"`
	TierSince      *time.Time `json:"tier_since,omitempty"`
}

// Webhook delivery outcomes of a closed trade.
const (
	WebhookDelivered = "DELIVERED"
	WebhookPending   = "PENDING" // waits for sendTrades, or for another try at WebhookRetryAt; also across a restart
	WebhookDropped   = "DROPPED" // not sent on purpose; the daily statement makes up for it
	WebhookFailed    = "FAILED"  // Zentrix refused it; sent again only on request
)

// Wait before a trade is sent again: doubles from the first to the longest.
const (
	webhookRetryFirst = 5 * time.Second
	webhookRetryMax   = 5 * time.Minute
)

// Trade is a closed trade plus whether its webhook was delivered, so a dropped
// webhook can be shown to be recovered by the daily statement.
type Trade struct {
	brokerv1.TradeLine
	WebhookDelivered bool   `json:"webhook_delivered"`
	WebhookStatus    string `json:"webhook_status,omitempty"`
	WebhookError     string `json:"webhook_error,omitempty"`
	// Tries that did not reach Zentrix, and when a PENDING trade is due again.
	WebhookAttempts int        `json:"webhook_attempts,omitempty"`
	WebhookRetryAt  *time.Time `json:"webhook_retry_at,omitempty"`
	// Set for trades closed from the terminal (not for generated ones).
	Side        string           `json:"side,omitempty"`
	OpenPrice   *decimal.Decimal `json:"open_price,omitempty"`
	ClosePrice  *decimal.Decimal `json:"close_price,omitempty"`
	Profit      *decimal.Decimal `json:"profit,omitempty"`
	CloseReason string           `json:"close_reason,omitempty"`
	Bot         bool             `json:"bot,omitempty"`
}

// Order sides and close reasons.
const (
	SideBuy  = "BUY"
	SideSell = "SELL"

	CloseManual = "MANUAL"
	CloseSL     = "SL"
	CloseTP     = "TP"
	CloseBot    = "BOT"
)

// Position is an open market order; its ticket becomes the trade ticket on close.
type Position struct {
	Ticket        string           `json:"ticket"`
	AccountNumber string           `json:"account_number"`
	Symbol        string           `json:"symbol"`
	Side          string           `json:"side"`
	Lots          decimal.Decimal  `json:"lots"`
	OpenPrice     decimal.Decimal  `json:"open_price"`
	OpenTime      time.Time        `json:"open_time"`
	SL            *decimal.Decimal `json:"sl,omitempty"`
	TP            *decimal.Decimal `json:"tp,omitempty"`
	// Set on positions the auto-trade bot opened: it closes them at CloseAt.
	Bot     bool       `json:"bot,omitempty"`
	CloseAt *time.Time `json:"close_at,omitempty"`
}

// Clawback is a recall settled on the statement of StatementDate.
type Clawback struct {
	brokerv1.ClawbackLine
	StatementDate string `json:"statement_date"`
}

// State is everything the simulated broker knows. It is saved as JSON after
// every change so statements of past days survive a restart.
type State struct {
	mu   sync.Mutex
	path string

	Clients     map[string]*Client                 `json:"clients"`
	Accounts    map[string]*brokerv1.AccountUpsert `json:"accounts"`
	Trades      []*Trade                           `json:"trades"`
	Clawbacks   []*Clawback                        `json:"clawbacks"`
	Positions   []*Position                        `json:"positions"`
	Balances    map[string]decimal.Decimal         `json:"balances"`
	Bots        map[string]*BotConfig              `json:"bots,omitempty"`
	WebhookURL  string                             `json:"webhook_url,omitempty"` // set from the UI; empty uses SIM_WEBHOOK_URL
	NextTicket  int64                              `json:"next_ticket"`
	NextAccount int64                              `json:"next_account"`
	Payouts     []*Payout                          `json:"payouts,omitempty"`
	NextPayout  int64                              `json:"next_payout,omitempty"`
	Sessions    map[string]Session                 `json:"sessions,omitempty"`
	// Undelivered counts the changes of each client since Zentrix last took him.
	Undelivered map[string]int64 `json:"undelivered,omitempty"`
	// UndeliveredAccounts is the same for accounts, by number.
	UndeliveredAccounts map[string]int64 `json:"undelivered_accounts,omitempty"`
}

func LoadState(path string) (*State, error) {
	st := &State{
		path:        path,
		Clients:     map[string]*Client{},
		Accounts:    map[string]*brokerv1.AccountUpsert{},
		Balances:    map[string]decimal.Decimal{},
		NextTicket:  88800001,
		NextAccount: 51200001,
	}
	if path == "" {
		return st, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("state file %s: %w", path, err)
	}
	st.path = path
	if st.Balances == nil {
		st.Balances = map[string]decimal.Decimal{}
	}
	return st, nil
}

// save must be called with mu held.
func (s *State) save() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// UpsertClient refuses an email another client has: it receives the sign-in codes.
func (s *State) UpsertClient(c Client) (*Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.Clients {
		if other.ClientID != c.ClientID && strings.EqualFold(other.Email, c.Email) {
			return nil, errors.New("email is already used by another client")
		}
	}
	cp := c
	s.Clients[c.ClientID] = &cp
	s.markUndelivered(c.ClientID)
	return &cp, s.save()
}

// markUndelivered must be called with mu held, and the state saved after it.
func (s *State) markUndelivered(clientID string) {
	if s.Undelivered == nil {
		s.Undelivered = map[string]int64{}
	}
	s.Undelivered[clientID]++
}

// undelivered holds the lines Zentrix has yet to take as they are now, with their counts in the state.
type undelivered struct {
	clients         []brokerv1.ClientUpsert
	accounts        []brokerv1.AccountUpsert
	clientVersions  map[string]int64
	accountVersions map[string]int64
}

func (s *State) undeliveredLines() undelivered {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := undelivered{clientVersions: maps.Clone(s.Undelivered), accountVersions: maps.Clone(s.UndeliveredAccounts)}
	for _, id := range slices.Sorted(maps.Keys(s.Undelivered)) {
		u.clients = append(u.clients, s.Clients[id].upsert())
	}
	for _, number := range slices.Sorted(maps.Keys(s.UndeliveredAccounts)) {
		u.accounts = append(u.accounts, *s.Accounts[number])
	}
	return u
}

// RecordDelivery stores what became of sent events. A client or account that changed after sent was read stays
// undelivered, and a trade that arrived once stays delivered.
func (s *State) RecordDelivery(events []brokerv1.WebhookEvent, sent undelivered, res PushResult, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	trades := map[string]string{}
	for _, e := range events {
		subject, failure := subjectOf(e), res.problem(e.EventID)
		switch {
		case e.EventType == brokerv1.EventTradeClosed:
			trades[subject.Ticket] = failure
		case failure != "":
		case e.EventType == brokerv1.EventClientUpsert && s.Undelivered[subject.ClientID] == sent.clientVersions[subject.ClientID]:
			delete(s.Undelivered, subject.ClientID)
		case e.EventType == brokerv1.EventAccountUpsert && s.UndeliveredAccounts[subject.AccountNumber] == sent.accountVersions[subject.AccountNumber]:
			delete(s.UndeliveredAccounts, subject.AccountNumber)
		}
	}
	if len(trades) > 0 {
		for _, t := range s.Trades {
			failure, ok := trades[t.Ticket]
			switch {
			case !ok || failure != "" && t.WebhookDelivered:
			case failure != "" && res.temporary():
				t.WebhookAttempts++
				retryAt := now.UTC().Add(webhookRetryDelay(t.WebhookAttempts))
				t.WebhookStatus, t.WebhookError, t.WebhookRetryAt = WebhookPending, failure, &retryAt
			case failure != "":
				t.WebhookStatus, t.WebhookError, t.WebhookAttempts, t.WebhookRetryAt = WebhookFailed, failure, 0, nil
			default:
				t.WebhookStatus, t.WebhookError, t.WebhookAttempts, t.WebhookRetryAt = WebhookDelivered, "", 0, nil
				t.WebhookDelivered = true
			}
		}
	}
	return s.save()
}

// webhookRetryDelay is the wait after the given number of failed tries.
func webhookRetryDelay(attempts int) time.Duration {
	delay := webhookRetryFirst
	for ; attempts > 1 && delay < webhookRetryMax; attempts-- {
		delay *= 2
	}
	return min(delay, webhookRetryMax)
}

// PendingTrades returns up to limit trades whose webhook is due, in the order they were closed.
func (s *State) PendingTrades(now time.Time, limit int) []Trade {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Trade
	for _, t := range s.Trades {
		due := t.WebhookRetryAt == nil || !now.Before(*t.WebhookRetryAt)
		if t.WebhookStatus == WebhookPending && due && len(out) < limit {
			out = append(out, *t)
		}
	}
	return out
}

// PlaceClient puts a client into the rebate tree from now on; moved is false when he stands there already. There can be any
// number of F0s. One who still has F1s stays an F0: Zentrix would refuse the report.
func (s *State) PlaceClient(id, tier, parent string, now time.Time) (c Client, moved bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, ok := s.Clients[id]
	if !ok {
		return Client{}, false, fmt.Errorf("unknown client %q", id)
	}
	if stored.Tier == tier && stored.ParentClientID == parent {
		return *stored, false, nil
	}
	if err := s.checkPlace(id, tier, parent); err != nil {
		return Client{}, false, err
	}
	since := now.UTC()
	stored.Tier, stored.ParentClientID, stored.TierSince = tier, parent, &since
	s.markUndelivered(id)
	return *stored, true, s.save()
}

// CheckPlace refuses a place the tree does not have, before anything of the client is stored.
func (s *State) CheckPlace(id, tier, parent string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkPlace(id, tier, parent)
}

// checkPlace: an F1 stands under an F0, an F2 under an F1 or F0, and nobody leaves people behind who need him. Needs mu.
func (s *State) checkPlace(id, tier, parent string) error {
	if parent != "" {
		upline, ok := s.Clients[parent]
		switch {
		case !ok:
			return fmt.Errorf("unknown upline %q", parent)
		case tier == brokerv1.TierF1 && upline.Tier != brokerv1.TierF0:
			return fmt.Errorf("the upline of an F1 must be an F0, %s is not", parent)
		case tier == brokerv1.TierF2 && upline.Tier != brokerv1.TierF0 && upline.Tier != brokerv1.TierF1:
			return fmt.Errorf("the upline of an F2 must be an F1 or F0, %s is not", parent)
		}
	}
	for _, c := range s.Clients {
		if c.ParentClientID != id {
			continue
		}
		if c.Tier == brokerv1.TierF1 && tier != brokerv1.TierF0 {
			return fmt.Errorf("%s still has F1s; give them another F0 first", id)
		}
		if c.Tier == brokerv1.TierF2 && tier == brokerv1.TierF2 {
			return fmt.Errorf("%s still has F2s; give them another upline first", id)
		}
	}
	return nil
}

func (s *State) Client(id string) (*Client, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.Clients[id]
	if !ok {
		return nil, false
	}
	cp := *c
	return &cp, true
}

// ClientByEmail finds the client that signs in with email (lower case).
func (s *State) ClientByEmail(email string) (Client, bool) {
	for _, c := range s.ClientList() {
		if strings.EqualFold(c.Email, email) {
			return c, true
		}
	}
	return Client{}, false
}

func (s *State) ClientList() []Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Client, 0, len(s.Clients))
	for _, c := range s.Clients {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ClientID < out[j].ClientID })
	return out
}

func (s *State) OpenAccount(clientID, platform, currency string) (*brokerv1.AccountUpsert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, err := s.openAccount(clientID, platform, currency, time.Now())
	if err != nil {
		return nil, err
	}
	return acc, s.save()
}

// OpenOwnAccount is OpenAccount for a customer himself, who may have a few only.
func (s *State) OpenOwnAccount(clientID, platform, currency string, now time.Time) (*brokerv1.AccountUpsert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	open := 0
	for _, a := range s.Accounts {
		if a.ClientID == clientID {
			open++
		}
	}
	if open >= memberMaxAccounts {
		return nil, tradingErr("TOO_MANY_ACCOUNTS", "at most %d accounts per customer", memberMaxAccounts)
	}
	acc, err := s.openAccount(clientID, platform, currency, now)
	if err != nil {
		return nil, err
	}
	return acc, s.save()
}

// openAccount must be called with mu held, and the state saved after it.
func (s *State) openAccount(clientID, platform, currency string, at time.Time) (*brokerv1.AccountUpsert, error) {
	if _, ok := s.Clients[clientID]; !ok {
		return nil, fmt.Errorf("unknown client %q", clientID)
	}
	now := at.UTC()
	acc := &brokerv1.AccountUpsert{
		ClientID:      clientID,
		AccountNumber: fmt.Sprint(s.NextAccount),
		Platform:      platform,
		AccountType:   brokerv1.AccountTypeFor(currency),
		Currency:      currency,
		Status:        brokerv1.AccountStatusActive,
		OpenedAt:      &now,
	}
	if err := acc.Validate(); err != nil {
		return nil, err
	}
	s.NextAccount++
	s.Accounts[acc.AccountNumber] = acc
	s.Balances[acc.AccountNumber] = initialBalance(currency)
	if s.UndeliveredAccounts == nil {
		s.UndeliveredAccounts = map[string]int64{}
	}
	s.UndeliveredAccounts[acc.AccountNumber]++
	cp := *acc
	return &cp, nil
}

// MemberView is the part of the state a customer may see: himself, his accounts and what happened on them. It has no
// rebate and no clawback: those show what the F0 above him gets.
type MemberView struct {
	Clients  map[string]Client                 `json:"clients"`
	Accounts map[string]brokerv1.AccountUpsert `json:"accounts"`
	Balances map[string]decimal.Decimal        `json:"balances"`
	Trades   []MemberTrade                     `json:"trades"`
}

// MemberTrade is a closed trade as the customer who made it sees it.
type MemberTrade struct {
	Ticket        string           `json:"ticket"`
	AccountNumber string           `json:"account_number"`
	Symbol        string           `json:"symbol"`
	Lots          decimal.Decimal  `json:"lots"`
	OpenTime      *time.Time       `json:"open_time,omitempty"`
	CloseTime     time.Time        `json:"close_time"`
	Side          string           `json:"side,omitempty"`
	OpenPrice     *decimal.Decimal `json:"open_price,omitempty"`
	ClosePrice    *decimal.Decimal `json:"close_price,omitempty"`
	Profit        *decimal.Decimal `json:"profit,omitempty"`
	CloseReason   string           `json:"close_reason,omitempty"`
	Bot           bool             `json:"bot,omitempty"`
}

func (t *Trade) forMember() MemberTrade {
	return MemberTrade{
		Ticket: t.Ticket, AccountNumber: t.AccountNumber, Symbol: t.Symbol, Lots: t.Lots, OpenTime: t.OpenTime, CloseTime: t.CloseTime,
		Side: t.Side, OpenPrice: t.OpenPrice, ClosePrice: t.ClosePrice, Profit: t.Profit, CloseReason: t.CloseReason, Bot: t.Bot,
	}
}

func (s *State) MemberView(c Client) MemberView {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.ParentClientID, c.TierSince = "", nil // who is above him is not his to read here
	v := MemberView{
		Clients: map[string]Client{c.ClientID: c}, Accounts: map[string]brokerv1.AccountUpsert{},
		Balances: map[string]decimal.Decimal{}, Trades: []MemberTrade{},
	}
	for n, a := range s.Accounts {
		if a.ClientID == c.ClientID {
			v.Accounts[n], v.Balances[n] = *a, s.balance(a)
		}
	}
	for i := len(s.Trades) - 1; i >= 0 && len(v.Trades) < memberTrades; i-- {
		if _, own := v.Accounts[s.Trades[i].AccountNumber]; own {
			v.Trades = append(v.Trades, s.Trades[i].forMember())
		}
	}
	slices.Reverse(v.Trades)
	return v
}

func (s *State) Account(number string) (*brokerv1.AccountUpsert, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.Accounts[number]
	if !ok {
		return nil, false
	}
	cp := *a
	return &cp, true
}

// AddTrade assigns the next ticket and stores the trade with its webhook status.
func (s *State) AddTrade(t brokerv1.TradeLine, webhook string) (*Trade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Ticket = fmt.Sprint(s.NextTicket)
	if err := t.Validate(); err != nil {
		return nil, err
	}
	s.NextTicket++
	tr := &Trade{TradeLine: t, WebhookStatus: webhook}
	s.Trades = append(s.Trades, tr)
	return tr, s.save()
}

// initialBalanceUSD is the demo deposit of a new account, in USD.
var initialBalanceUSD = decimal.NewFromInt(10_000_000)

// initialBalance is the demo deposit of a new account in its own currency.
func initialBalance(currency string) decimal.Decimal {
	return usdToAccount(initialBalanceUSD, currency)
}

// SetBalances sets the balance (given in USD) of one account, or of every account when number is empty.
func (s *State) SetBalances(number string, usd decimal.Decimal) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if number != "" {
		if _, ok := s.Accounts[number]; !ok {
			return nil, tradingErr("UNKNOWN_ACCOUNT", "account %s not found", number)
		}
	}
	var done []string
	for n, acc := range s.Accounts {
		if number != "" && n != number {
			continue
		}
		s.Balances[n] = usdToAccount(usd, acc.Currency)
		done = append(done, n)
	}
	sort.Strings(done)
	return done, s.save()
}

// balance must be called with mu held; accounts saved before balances existed get the deposit.
func (s *State) balance(acc *brokerv1.AccountUpsert) decimal.Decimal {
	if b, ok := s.Balances[acc.AccountNumber]; ok {
		return b
	}
	return initialBalance(acc.Currency)
}

// TradingError is a refused order; Code lets the UI show its own wording.
type TradingError struct {
	Code string
	Msg  string
}

func (e *TradingError) Error() string { return e.Msg }

func tradingErr(code, format string, args ...any) error {
	return &TradingError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// OrderRequest opens a market position.
type OrderRequest struct {
	AccountNumber string           `json:"account_number"`
	Symbol        string           `json:"symbol"`
	Side          string           `json:"side"`
	Lots          decimal.Decimal  `json:"lots"`
	SL            *decimal.Decimal `json:"sl"`
	TP            *decimal.Decimal `json:"tp"`
	// Bot orders only, never decoded from a request.
	Bot     bool          `json:"-"`
	HoldFor time.Duration `json:"-"`
}

// OpenPosition fills req at the quote (ask for BUY, bid for SELL) if the account has the free margin.
func (s *State) OpenPosition(req OrderRequest, quote func(string) (Quote, bool), now time.Time) (*Position, error) {
	in, ok := instrument(req.Symbol)
	q, okQ := quote(req.Symbol)
	if !ok || !okQ {
		return nil, tradingErr("UNKNOWN_SYMBOL", "unknown symbol %q", req.Symbol)
	}
	if req.Side != SideBuy && req.Side != SideSell {
		return nil, tradingErr("INVALID_SIDE", "side must be BUY or SELL")
	}
	if !req.Lots.IsPositive() || req.Lots.Exponent() < -2 || req.Lots.GreaterThan(decimal.NewFromInt(100)) {
		return nil, tradingErr("INVALID_LOTS", "lots must be 0.01..100 with at most 2 decimals")
	}
	price := q.Ask
	if req.Side == SideSell {
		price = q.Bid
	}
	// SL below / TP above the fill for BUY, the other way round for SELL.
	check := func(level *decimal.Decimal, below bool, code string) error {
		if level == nil {
			return nil
		}
		if !level.IsPositive() || (below && !level.LessThan(price)) || (!below && !level.GreaterThan(price)) {
			return tradingErr(code, "%s is on the wrong side of the price %s", code, price)
		}
		return nil
	}
	if err := check(req.SL, req.Side == SideBuy, "INVALID_SL"); err != nil {
		return nil, err
	}
	if err := check(req.TP, req.Side == SideSell, "INVALID_TP"); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.Accounts[req.AccountNumber]
	if !ok {
		return nil, tradingErr("UNKNOWN_ACCOUNT", "unknown account %q", req.AccountNumber)
	}
	if acc.Status != brokerv1.AccountStatusActive {
		return nil, tradingErr("ACCOUNT_ARCHIVED", "account %s is archived", acc.AccountNumber)
	}
	need := marginOf(in, req.Lots, price, acc.Currency)
	if free := s.freeMargin(acc, quote); need.GreaterThan(free) {
		return nil, tradingErr("INSUFFICIENT_MARGIN", "needs %s margin, %s free", need, free)
	}
	pos := &Position{
		Ticket: fmt.Sprint(s.NextTicket), AccountNumber: acc.AccountNumber, Symbol: in.Symbol, Side: req.Side,
		Lots: req.Lots, OpenPrice: price, OpenTime: now.UTC(), SL: req.SL, TP: req.TP,
	}
	if req.Bot {
		pos.Bot = true
		closeAt := now.UTC().Add(req.HoldFor)
		pos.CloseAt = &closeAt
	}
	s.NextTicket++
	s.Positions = append(s.Positions, pos)
	return pos, s.save()
}

// ClosePosition closes ticket at q, books the P/L and records the trade with
// its rebate (rebatePerLotUSD, x100 for cent accounts) and webhook status.
func (s *State) ClosePosition(ticket string, q Quote, reason, webhook string, rebatePerLotUSD decimal.Decimal, now time.Time) (*Trade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, p := range s.Positions {
		if p.Ticket == ticket {
			idx = i
		}
	}
	if idx < 0 {
		return nil, tradingErr("UNKNOWN_POSITION", "position %s is not open", ticket)
	}
	pos := s.Positions[idx]
	acc, ok := s.Accounts[pos.AccountNumber]
	in, okIn := instrument(pos.Symbol)
	if !ok || !okIn {
		return nil, tradingErr("UNKNOWN_ACCOUNT", "position %s refers to an unknown account or symbol", ticket)
	}
	price := q.Bid
	if pos.Side == SideSell {
		price = q.Ask
	}
	profit := profitOf(in, pos.Side, pos.Lots, pos.OpenPrice, price, acc.Currency)
	openTime, openPrice := pos.OpenTime, pos.OpenPrice

	line := brokerv1.TradeLine{
		Ticket: pos.Ticket, AccountNumber: acc.AccountNumber, Symbol: pos.Symbol, Lots: pos.Lots,
		OpenTime: &openTime, CloseTime: now.UTC(),
		RebateAmount: usdToAccount(pos.Lots.Mul(rebatePerLotUSD), acc.Currency).Truncate(6), RebateCurrency: acc.Currency,
	}
	if err := line.Validate(); err != nil {
		return nil, err
	}
	tr := &Trade{TradeLine: line, WebhookStatus: webhook, Side: pos.Side, OpenPrice: &openPrice, ClosePrice: &price, Profit: &profit, CloseReason: reason, Bot: pos.Bot}
	s.Positions = append(s.Positions[:idx], s.Positions[idx+1:]...)
	s.Balances[acc.AccountNumber] = s.balance(acc).Add(profit)
	s.Trades = append(s.Trades, tr)
	cp := *tr
	return &cp, s.save()
}

// OpenPositions returns copies of every open position.
func (s *State) OpenPositions() []Position {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Position, 0, len(s.Positions))
	for _, p := range s.Positions {
		out = append(out, *p)
	}
	return out
}

// PositionView is an open position valued at the current price.
type PositionView struct {
	Position
	CurrentPrice decimal.Decimal `json:"current_price"`
	Profit       decimal.Decimal `json:"profit"`
}

// AccountView is what the terminal shows for one account.
type AccountView struct {
	Account     brokerv1.AccountUpsert `json:"account"`
	Balance     decimal.Decimal        `json:"balance"`
	Equity      decimal.Decimal        `json:"equity"`
	Margin      decimal.Decimal        `json:"margin"`
	FreeMargin  decimal.Decimal        `json:"free_margin"`
	MarginLevel *decimal.Decimal       `json:"margin_level"` // percent; nil without open positions
	Positions   []PositionView         `json:"positions"`
	Bot         BotConfig              `json:"bot"`
}

// AccountView values the account's positions with quote.
func (s *State) AccountView(number string, quote func(string) (Quote, bool)) (*AccountView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.Accounts[number]
	if !ok {
		return nil, tradingErr("UNKNOWN_ACCOUNT", "unknown account %q", number)
	}
	v := &AccountView{Account: *acc, Balance: s.balance(acc), Positions: []PositionView{}, Bot: s.bot(number)}
	floating := decimal.Zero
	for i := len(s.Positions) - 1; i >= 0; i-- {
		p := s.Positions[i]
		if p.AccountNumber != number {
			continue
		}
		in, _ := instrument(p.Symbol)
		q, _ := quote(p.Symbol)
		price := q.Bid
		if p.Side == SideSell {
			price = q.Ask
		}
		pv := PositionView{Position: *p, CurrentPrice: price, Profit: profitOf(in, p.Side, p.Lots, p.OpenPrice, price, acc.Currency)}
		floating = floating.Add(pv.Profit)
		v.Margin = v.Margin.Add(marginOf(in, p.Lots, p.OpenPrice, acc.Currency))
		v.Positions = append(v.Positions, pv)
	}
	v.Equity = v.Balance.Add(floating)
	v.FreeMargin = v.Equity.Sub(v.Margin)
	if v.Margin.IsPositive() {
		lvl := v.Equity.Div(v.Margin).Mul(decimal.NewFromInt(100)).Round(1)
		v.MarginLevel = &lvl
	}
	return v, nil
}

// freeMargin must be called with mu held: equity minus the margin in use.
func (s *State) freeMargin(acc *brokerv1.AccountUpsert, quote func(string) (Quote, bool)) decimal.Decimal {
	free := s.balance(acc)
	for _, p := range s.Positions {
		if p.AccountNumber != acc.AccountNumber {
			continue
		}
		in, _ := instrument(p.Symbol)
		q, _ := quote(p.Symbol)
		price := q.Bid
		if p.Side == SideSell {
			price = q.Ask
		}
		free = free.Add(profitOf(in, p.Side, p.Lots, p.OpenPrice, price, acc.Currency)).Sub(marginOf(in, p.Lots, p.OpenPrice, acc.Currency))
	}
	return free
}

func (s *State) Trade(ticket string) (*Trade, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Trades {
		if t.Ticket == ticket {
			cp := *t
			return &cp, true
		}
	}
	return nil, false
}

// Recalled is what the clawbacks of a trade add up to.
func (s *State) Recalled(ticket string) decimal.Decimal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recalled(ticket)
}

// recalled must be called with mu held.
func (s *State) recalled(ticket string) decimal.Decimal {
	sum := decimal.Zero
	for _, c := range s.Clawbacks {
		if c.OriginalTicket == ticket {
			sum = sum.Add(c.Amount)
		}
	}
	return sum
}

// AddClawback records a recall of one trade on statementDate, refusing to
// recall more than the trade paid (as the real broker would).
func (s *State) AddClawback(ticket string, amount decimal.Decimal, reason, statementDate string) (*Clawback, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var orig *Trade
	for _, t := range s.Trades {
		if t.Ticket == ticket {
			orig = t
		}
	}
	if orig == nil {
		return nil, fmt.Errorf("unknown ticket %q", ticket)
	}
	for _, c := range s.Clawbacks {
		if c.OriginalTicket == ticket && c.StatementDate == statementDate {
			return nil, fmt.Errorf("ticket %s already has a clawback on the %s statement", ticket, statementDate)
		}
	}
	if total := s.recalled(ticket).Add(amount); total.GreaterThan(orig.RebateAmount) {
		return nil, fmt.Errorf("would recall %s of %s paid", total, orig.RebateAmount)
	}
	cb := &Clawback{
		ClawbackLine: brokerv1.ClawbackLine{
			OriginalTicket: ticket, AccountNumber: orig.AccountNumber,
			Amount: amount, Currency: orig.RebateCurrency, Reason: reason,
		},
		StatementDate: statementDate,
	}
	if err := cb.Validate(); err != nil {
		return nil, err
	}
	s.Clawbacks = append(s.Clawbacks, cb)
	return cb, s.save()
}

// Statement builds the daily statement for date (UTC): every client and
// account (upserts are idempotent), the trades closed that day and the
// clawbacks settled that day.
func (s *State) Statement(date string) (*brokerv1.Statement, error) {
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return nil, errors.New("date must be YYYY-MM-DD")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	st := &brokerv1.Statement{
		SchemaVersion: brokerv1.SchemaVersion, StatementDate: date,
		Clients: []brokerv1.ClientUpsert{}, Accounts: []brokerv1.AccountUpsert{},
		Trades: []brokerv1.TradeLine{}, Clawbacks: []brokerv1.ClawbackLine{},
	}
	for _, c := range s.Clients {
		st.Clients = append(st.Clients, c.upsert())
	}
	for _, a := range s.Accounts {
		st.Accounts = append(st.Accounts, *a)
	}
	sort.Slice(st.Clients, func(i, j int) bool { return st.Clients[i].ClientID < st.Clients[j].ClientID })
	sort.Slice(st.Accounts, func(i, j int) bool { return st.Accounts[i].AccountNumber < st.Accounts[j].AccountNumber })

	for _, t := range s.Trades {
		if t.CloseTime.UTC().Format(time.DateOnly) == date {
			st.Trades = append(st.Trades, t.TradeLine)
			st.Totals.RebateTotalUsd = st.Totals.RebateTotalUsd.Add(brokerv1.ToUsd(t.RebateAmount, t.RebateCurrency))
		}
	}
	for _, c := range s.Clawbacks {
		if c.StatementDate == date {
			st.Clawbacks = append(st.Clawbacks, c.ClawbackLine)
			st.Totals.ClawbackTotalUsd = st.Totals.ClawbackTotalUsd.Add(brokerv1.ToUsd(c.Amount, c.Currency))
		}
	}
	st.Totals.TradeCount, st.Totals.ClawbackCount = len(st.Trades), len(st.Clawbacks)
	return st, nil
}

func (c Client) upsert() brokerv1.ClientUpsert {
	line := brokerv1.ClientUpsert{
		ClientID: c.ClientID, IsPartner: c.IsPartner, PartnerCode: c.PartnerCode, Name: c.Name,
		Tier: c.Tier, ParentClientID: c.ParentClientID, TierSince: c.TierSince,
	}
	if strings.EqualFold(c.Name, c.Email) {
		line.Name = "" // a client without a name: his inbox is not one
	}
	return line
}
