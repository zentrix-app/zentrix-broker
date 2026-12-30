// Package brokerv1 is the inbound broker data contract v1
// (docs/business/broker-data-contract.md). broker-svc consumes it and the
// broker simulator (tools/broker-sim) produces it, so both share one definition.
package brokerv1

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts"
)

// Brokers deliver the contract two ways:
//   - push: webhook events (CLIENT_UPSERT, ACCOUNT_UPSERT, TRADE_CLOSED), near real time;
//   - daily statement: pulled by Zentrix or uploaded by an admin. It repeats
//     the day's trades (filling any webhook gap) and is the only channel for
//     clawbacks, which the broker settles per order on each statement.
//
// The F0/F1/F2 tree comes only from the tier fields of ClientUpsert; partner status is stored but moves nobody.

const SchemaVersion = "1.0"

// Event types of a webhook.
const (
	EventClientUpsert  = "CLIENT_UPSERT"
	EventAccountUpsert = "ACCOUNT_UPSERT"
	EventTradeClosed   = "TRADE_CLOSED"
)

const (
	PlatformMT4 = "MT4"
	PlatformMT5 = "MT5"

	AccountTypeStandard = "STANDARD"
	AccountTypeCent     = "CENT"

	AccountStatusActive   = "ACTIVE"
	AccountStatusArchived = "ARCHIVED"
)

// Limits keep one request from monopolising the service.
const (
	MaxWebhookEvents  = 1000
	MaxStatementLines = 200000
)

const (
	ReasonScalping   = "SCALPING"
	ReasonFraud      = "FRAUD"
	ReasonChargeback = "CHARGEBACK"
	ReasonOther      = "OTHER"
)

var clawbackReasons = map[string]bool{
	ReasonScalping:   true,
	ReasonFraud:      true,
	ReasonChargeback: true,
	ReasonOther:      true,
}

// Tiers of the rebate tree: master, agent, trader.
const (
	TierF0 = "F0"
	TierF1 = "F1"
	TierF2 = "F2"
)

// ClientUpsert reports who a client is on the broker side and, with Tier, his place in the rebate tree.
type ClientUpsert struct {
	ClientID    string `json:"client_id"`
	IsPartner   bool   `json:"is_partner"`
	PartnerCode string `json:"partner_code,omitempty"`
	// Name is shown until the client signs in to Zentrix.
	Name string `json:"name,omitempty"`
	// Tier is F0, F1 or F2; empty means the line says nothing about the tree.
	Tier string `json:"tier,omitempty"`
	// ParentClientID is the F0 of an F1, or the F1 or F0 of an F2 (empty: nobody's client yet, his trades wait).
	ParentClientID string `json:"parent_client_id,omitempty"`
	// TierSince is when the position started; default: when the line was reported.
	TierSince *time.Time `json:"tier_since,omitempty"`
}

// AccountUpsert reports that a trading account belongs to a client.
type AccountUpsert struct {
	ClientID      string     `json:"client_id"`
	AccountNumber string     `json:"account_number"`
	Platform      string     `json:"platform"`
	AccountType   string     `json:"account_type"`
	Currency      string     `json:"currency"`
	Status        string     `json:"status"`
	OpenedAt      *time.Time `json:"opened_at,omitempty"`
}

// TradeLine is a closed trade with the rebate the broker pays for it.
type TradeLine struct {
	Ticket         string          `json:"ticket"`
	AccountNumber  string          `json:"account_number"`
	Symbol         string          `json:"symbol"`
	Lots           decimal.Decimal `json:"lots"`
	OpenTime       *time.Time      `json:"open_time,omitempty"`
	CloseTime      time.Time       `json:"close_time"`
	RebateAmount   decimal.Decimal `json:"rebate_amount"`
	RebateCurrency string          `json:"rebate_currency"`
}

// ClawbackLine recalls (part of) the rebate of one earlier trade.
type ClawbackLine struct {
	// ClawbackID is optional; without it the line is identified by statement
	// date + original ticket (one recall per order per statement).
	ClawbackID     string          `json:"clawback_id,omitempty"`
	OriginalTicket string          `json:"original_ticket"`
	AccountNumber  string          `json:"account_number"`
	Amount         decimal.Decimal `json:"amount"`
	Currency       string          `json:"currency"`
	Reason         string          `json:"reason"`
}

// WebhookEnvelope is the body of POST /webhooks/:broker.
type WebhookEnvelope struct {
	SchemaVersion string         `json:"schema_version"`
	Events        []WebhookEvent `json:"events"`
}

// WebhookEvent wraps one typed payload.
type WebhookEvent struct {
	EventID    string          `json:"event_id"`
	EventType  string          `json:"event_type"`
	OccurredAt time.Time       `json:"occurred_at"`
	Data       json.RawMessage `json:"data" swaggertype:"object"`
}

// Statement is the broker's daily statement.
type Statement struct {
	SchemaVersion string          `json:"schema_version"`
	StatementDate string          `json:"statement_date"` // YYYY-MM-DD
	Clients       []ClientUpsert  `json:"clients"`
	Accounts      []AccountUpsert `json:"accounts"`
	Trades        []TradeLine     `json:"trades"`
	Clawbacks     []ClawbackLine  `json:"clawbacks"`
	Totals        StatementTotals `json:"totals"`
}

// StatementTotals let Zentrix detect a truncated or altered statement. Amounts
// are in USD (USC lines divided by 100).
type StatementTotals struct {
	TradeCount       int             `json:"trade_count"`
	ClawbackCount    int             `json:"clawback_count"`
	RebateTotalUsd   decimal.Decimal `json:"rebate_total_usd"`
	ClawbackTotalUsd decimal.Decimal `json:"clawback_total_usd"`
}

// Validate checks the envelope version and event count bounds.
func (w *WebhookEnvelope) Validate() error {
	if w == nil {
		return errors.New("webhook envelope is nil")
	}
	if w.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schema_version %q", w.SchemaVersion)
	}
	if len(w.Events) == 0 || len(w.Events) > MaxWebhookEvents {
		return fmt.Errorf("events must contain 1..%d items", MaxWebhookEvents)
	}
	return nil
}

// Longest identifiers the database stores.
const (
	maxClientIDLen      = 100
	maxPartnerCodeLen   = 100
	maxNameLen          = 200
	maxAccountNumberLen = 50
	maxTicketLen        = 120
	maxSymbolLen        = 20

	// maxExponent refuses numbers such as 1e999999999, which would exhaust memory as soon as they are added or printed.
	maxExponent = 30
)

// Amounts the wallet can store.
var (
	maxAmount = decimal.New(1, 14)
	maxLots   = decimal.New(1, 10)
)

func tooLarge(d, limit decimal.Decimal) bool {
	return d.Exponent() > maxExponent || d.GreaterThanOrEqual(limit)
}

// SaneNumber reports whether d can be added and printed safely; call it before formatting a number from outside.
func SaneNumber(d decimal.Decimal) bool {
	return d.Exponent() <= maxExponent && d.Exponent() >= -maxExponent
}

// checkText refuses text PostgreSQL cannot store, so bad data rejects its line instead of failing the batch.
func checkText(field, value string, limit int) error {
	if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return fmt.Errorf("%s contains invalid characters", field)
	}
	if utf8.RuneCountInString(value) > limit {
		return fmt.Errorf("%s is longer than %d characters", field, limit)
	}
	return nil
}

// minTierSince refuses the zero dates some systems send for "unknown".
var minTierSince = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

func (c ClientUpsert) Validate() error {
	if strings.TrimSpace(c.ClientID) == "" {
		return errors.New("client_id is required")
	}
	if err := checkText("client_id", c.ClientID, maxClientIDLen); err != nil {
		return err
	}
	if err := checkText("partner_code", c.PartnerCode, maxPartnerCodeLen); err != nil {
		return err
	}
	if err := checkText("name", c.Name, maxNameLen); err != nil {
		return err
	}
	return c.validateTier(time.Now())
}

func (c ClientUpsert) validateTier(now time.Time) error {
	hasParent := strings.TrimSpace(c.ParentClientID) != ""
	switch c.Tier {
	case "":
		if c.ParentClientID != "" || c.TierSince != nil {
			return errors.New("parent_client_id and tier_since need a tier")
		}
		return nil
	case TierF0:
		if c.ParentClientID != "" {
			return errors.New("an F0 has no parent_client_id")
		}
	case TierF1:
		if !hasParent {
			return errors.New("parent_client_id is required for an F1")
		}
	case TierF2:
		if c.ParentClientID != "" && !hasParent {
			return errors.New("parent_client_id is blank")
		}
	default:
		return errors.New("tier must be F0, F1 or F2")
	}
	if err := checkText("parent_client_id", c.ParentClientID, maxClientIDLen); err != nil {
		return err
	}
	if c.ParentClientID == c.ClientID {
		return errors.New("a client cannot be his own parent")
	}
	if c.TierSince != nil && (c.TierSince.After(now.Add(WebhookTolerance)) || c.TierSince.Before(minTierSince)) {
		return errors.New("tier_since is out of range")
	}
	return nil
}

func (a AccountUpsert) Validate() error {
	if strings.TrimSpace(a.ClientID) == "" {
		return errors.New("client_id is required")
	}
	if strings.TrimSpace(a.AccountNumber) == "" {
		return errors.New("account_number is required")
	}
	if err := checkText("client_id", a.ClientID, maxClientIDLen); err != nil {
		return err
	}
	if err := checkText("account_number", a.AccountNumber, maxAccountNumberLen); err != nil {
		return err
	}
	if a.Platform != PlatformMT4 && a.Platform != PlatformMT5 {
		return errors.New("platform must be MT4 or MT5")
	}
	if a.Status != AccountStatusActive && a.Status != AccountStatusArchived {
		return errors.New("status must be ACTIVE or ARCHIVED")
	}
	return checkTypeCurrency(a.AccountType, a.Currency)
}

// checkTypeCurrency enforces CENT <=> USC and STANDARD <=> USD.
func checkTypeCurrency(accountType, currency string) error {
	switch {
	case accountType == AccountTypeStandard && currency == contracts.CurrencyUSD,
		accountType == AccountTypeCent && currency == contracts.CurrencyUSC:
		return nil
	case accountType != AccountTypeStandard && accountType != AccountTypeCent:
		return errors.New("account_type must be STANDARD or CENT")
	default:
		return errors.New("currency must be USD for STANDARD and USC for CENT accounts")
	}
}

// AccountTypeFor derives the account type from the rebate currency.
func AccountTypeFor(currency string) string {
	if currency == contracts.CurrencyUSC {
		return AccountTypeCent
	}
	return AccountTypeStandard
}

func (t TradeLine) Validate() error {
	if strings.TrimSpace(t.Ticket) == "" {
		return errors.New("ticket is required")
	}
	if strings.TrimSpace(t.AccountNumber) == "" {
		return errors.New("account_number is required")
	}
	if err := checkText("account_number", t.AccountNumber, maxAccountNumberLen); err != nil {
		return err
	}
	if err := checkText("ticket", t.Ticket, maxTicketLen); err != nil {
		return err
	}
	if strings.TrimSpace(t.Symbol) == "" {
		return errors.New("symbol is required")
	}
	if err := checkText("symbol", t.Symbol, maxSymbolLen); err != nil {
		return err
	}
	if !t.Lots.IsPositive() || t.Lots.Exponent() < -2 {
		return errors.New("lots must be positive with at most 2 decimals")
	}
	if tooLarge(t.Lots, maxLots) {
		return errors.New("lots is too large")
	}
	if t.CloseTime.IsZero() {
		return errors.New("close_time is required")
	}
	if t.RebateAmount.IsNegative() {
		return errors.New("rebate_amount must not be negative (clawbacks come on the statement)")
	}
	if t.RebateAmount.Exponent() < -6 {
		return errors.New("rebate_amount has more than 6 decimals")
	}
	if tooLarge(t.RebateAmount, maxAmount) {
		return errors.New("rebate_amount is too large")
	}
	if t.RebateCurrency != contracts.CurrencyUSD && t.RebateCurrency != contracts.CurrencyUSC {
		return errors.New("rebate_currency must be USD or USC")
	}
	return nil
}

func (c ClawbackLine) Validate() error {
	if strings.TrimSpace(c.OriginalTicket) == "" {
		return errors.New("original_ticket is required")
	}
	if strings.TrimSpace(c.AccountNumber) == "" {
		return errors.New("account_number is required")
	}
	if err := checkText("account_number", c.AccountNumber, maxAccountNumberLen); err != nil {
		return err
	}
	if err := checkText("original_ticket", c.OriginalTicket, maxTicketLen); err != nil {
		return err
	}
	if err := checkText("clawback_id", c.ID(time.DateOnly), maxTicketLen); err != nil {
		return err
	}
	if !c.Amount.IsPositive() {
		return errors.New("amount must be positive")
	}
	if c.Amount.Exponent() < -6 {
		return errors.New("amount has more than 6 decimals")
	}
	if tooLarge(c.Amount, maxAmount) {
		return errors.New("amount is too large")
	}
	if c.Currency != contracts.CurrencyUSD && c.Currency != contracts.CurrencyUSC {
		return errors.New("currency must be USD or USC")
	}
	if !clawbackReasons[c.Reason] {
		return errors.New("reason must be SCALPING, FRAUD, CHARGEBACK or OTHER")
	}
	return nil
}

// ID returns the clawback's idempotency key.
func (c ClawbackLine) ID(statementDate string) string {
	if c.ClawbackID != "" {
		return c.ClawbackID
	}
	return "CB-" + statementDate + "-" + c.OriginalTicket
}

// ToUsd converts a broker amount to USD (100 USC = 1 USD).
func ToUsd(amount decimal.Decimal, currency string) decimal.Decimal {
	if currency == contracts.CurrencyUSC {
		return amount.Div(decimal.NewFromInt(100))
	}
	return amount
}

// ValidateHeader checks the statement envelope and that its totals match its
// lines. A mismatch means the file is truncated or altered, so nothing in it
// is processed.
// MaxTotalsRoundingSkew allows for 6-decimal rounding differences when
// converting cent accounts (USC / 100), conforming to Zentrix NUMERIC(20,6) precision.
var MaxTotalsRoundingSkew = decimal.New(1, -6) // 0.000001 USD

// TotalsMatch checks if reported totals equal computed totals, allowing
// for 6-decimal rounding differences when converting cent accounts (USC / 100).
func TotalsMatch(reported, computed decimal.Decimal) bool {
	if reported.Equal(computed) {
		return true
	}
	return reported.Sub(computed).Abs().LessThanOrEqual(MaxTotalsRoundingSkew)
}

func (s *Statement) ValidateHeader() error {
	if s == nil {
		return errors.New("statement is nil")
	}
	if err := s.validateEnvelope(); err != nil {
		return err
	}
	rebate, clawback := s.calculateTotals()
	return s.validateTotals(rebate, clawback)
}

// minStatementDate predates every broker on the platform; older dates are typos or attacks.
var minStatementDate = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// ParseStatementDate accepts YYYY-MM-DD from 2000-01-01 to one day ahead of UTC.
func ParseStatementDate(value string) (time.Time, error) {
	return parseStatementDate(value, time.Now())
}

// One day ahead covers brokers in time zones up to UTC+14, whose local date is already tomorrow in UTC.
func parseStatementDate(value string, now time.Time) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return time.Time{}, errors.New("statement_date must be YYYY-MM-DD")
	}
	if d.Before(minStatementDate) || d.After(now.UTC().AddDate(0, 0, 1)) {
		return time.Time{}, errors.New("statement_date is out of range")
	}
	return d, nil
}

func (s *Statement) validateEnvelope() error {
	if s.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schema_version %q", s.SchemaVersion)
	}
	if _, err := ParseStatementDate(s.StatementDate); err != nil {
		return err
	}
	lines := len(s.Clients) + len(s.Accounts) + len(s.Trades) + len(s.Clawbacks)
	if lines > MaxStatementLines {
		return fmt.Errorf("statement has %d lines, limit is %d", lines, MaxStatementLines)
	}
	for _, t := range s.Trades {
		if !SaneNumber(t.Lots) || !SaneNumber(t.RebateAmount) {
			return errors.New("a trade has a number out of range")
		}
	}
	for _, c := range s.Clawbacks {
		if !SaneNumber(c.Amount) {
			return errors.New("a clawback has a number out of range")
		}
	}
	if !SaneNumber(s.Totals.RebateTotalUsd) || !SaneNumber(s.Totals.ClawbackTotalUsd) {
		return errors.New("totals are out of range")
	}
	return nil
}

func (s *Statement) calculateTotals() (rebate, clawback decimal.Decimal) {
	rebate = decimal.Zero
	for _, t := range s.Trades {
		rebate = rebate.Add(ToUsd(t.RebateAmount, t.RebateCurrency))
	}
	clawback = decimal.Zero
	for _, c := range s.Clawbacks {
		clawback = clawback.Add(ToUsd(c.Amount, c.Currency))
	}
	return rebate, clawback
}

func (s *Statement) validateTotals(rebate, clawback decimal.Decimal) error {
	if s.Totals.TradeCount != len(s.Trades) {
		return fmt.Errorf("totals.trade_count is %d but the statement has %d trades", s.Totals.TradeCount, len(s.Trades))
	}
	if s.Totals.ClawbackCount != len(s.Clawbacks) {
		return fmt.Errorf("totals.clawback_count is %d but the statement has %d clawbacks", s.Totals.ClawbackCount, len(s.Clawbacks))
	}
	if !TotalsMatch(s.Totals.RebateTotalUsd, rebate) {
		return fmt.Errorf("totals.rebate_total_usd is %s but the trades add up to %s", s.Totals.RebateTotalUsd, rebate)
	}
	if !TotalsMatch(s.Totals.ClawbackTotalUsd, clawback) {
		return fmt.Errorf("totals.clawback_total_usd is %s but the clawbacks add up to %s", s.Totals.ClawbackTotalUsd, clawback)
	}
	return nil
}
