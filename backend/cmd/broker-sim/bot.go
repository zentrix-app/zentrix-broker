package main

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

// BotConfig makes an account trade by itself: every Interval it opens a random
// market order and closes it after about Hold. Stats count since it was last switched on.
type BotConfig struct {
	Enabled     bool            `json:"enabled"`
	IntervalSec int             `json:"interval_sec"`
	HoldSec     int             `json:"hold_sec"`
	MinLots     decimal.Decimal `json:"min_lots"`
	MaxLots     decimal.Decimal `json:"max_lots"`
	Symbols     []string        `json:"symbols"`
	MaxOpen     int             `json:"max_open"`
	DropRate    int             `json:"drop_rate"` // percent of closes whose webhook is dropped

	Trades     int             `json:"trades"`
	Rebate     decimal.Decimal `json:"rebate"`
	LastError  string          `json:"last_error,omitempty"`
	StartedAt  *time.Time      `json:"started_at,omitempty"`
	NextOpenAt time.Time       `json:"next_open_at"`
}

func defaultBot() BotConfig {
	symbols := make([]string, 0, len(instruments))
	for _, in := range instruments {
		symbols = append(symbols, in.Symbol)
	}
	return BotConfig{
		IntervalSec: 10, HoldSec: 30, MaxOpen: 3, Symbols: symbols,
		MinLots: decimal.RequireFromString("0.01"), MaxLots: decimal.RequireFromString("0.50"),
	}
}

// validate checks the user-editable settings.
func (c *BotConfig) validate() error {
	switch {
	case c.IntervalSec < 2 || c.IntervalSec > 3600:
		return tradingErr("INVALID_BOT", "interval_sec must be 2..3600")
	case c.HoldSec < 5 || c.HoldSec > 86400:
		return tradingErr("INVALID_BOT", "hold_sec must be 5..86400")
	case c.MaxOpen < 1 || c.MaxOpen > 20:
		return tradingErr("INVALID_BOT", "max_open must be 1..20")
	case c.DropRate < 0 || c.DropRate > 100:
		return tradingErr("INVALID_BOT", "drop_rate must be 0..100")
	}
	minL, maxL := decimal.RequireFromString("0.01"), decimal.NewFromInt(100)
	if c.MinLots.LessThan(minL) || c.MaxLots.GreaterThan(maxL) || c.MinLots.GreaterThan(c.MaxLots) ||
		c.MinLots.Exponent() < -2 || c.MaxLots.Exponent() < -2 {
		return tradingErr("INVALID_BOT", "lots must be 0.01..100 with at most 2 decimals, min <= max")
	}
	if len(c.Symbols) == 0 {
		return tradingErr("INVALID_BOT", "pick at least one symbol")
	}
	for i, sym := range c.Symbols {
		c.Symbols[i] = strings.ToUpper(sym)
		if _, ok := instrument(c.Symbols[i]); !ok {
			return tradingErr("INVALID_BOT", "unknown symbol %q", sym)
		}
	}
	return nil
}

// bot must be called with mu held.
func (s *State) bot(number string) BotConfig {
	if c, ok := s.Bots[number]; ok {
		cp := *c
		cp.Symbols = append([]string(nil), c.Symbols...)
		return cp
	}
	return defaultBot()
}

func (s *State) Bot(number string) BotConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bot(number)
}

// SetBot stores new settings; switching the bot on resets its stats and opens right away.
func (s *State) SetBot(number string, cfg BotConfig, now time.Time) (BotConfig, error) {
	if err := cfg.validate(); err != nil {
		return BotConfig{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.Accounts[number]
	if !ok {
		return BotConfig{}, tradingErr("UNKNOWN_ACCOUNT", "unknown account %q", number)
	}
	if cfg.Enabled && acc.Status != brokerv1.AccountStatusActive {
		return BotConfig{}, tradingErr("ACCOUNT_ARCHIVED", "account %s is archived", number)
	}
	prev := s.bot(number)
	cfg.Trades, cfg.Rebate, cfg.StartedAt, cfg.NextOpenAt, cfg.LastError = prev.Trades, prev.Rebate, prev.StartedAt, prev.NextOpenAt, prev.LastError
	if cfg.Enabled && !prev.Enabled {
		started := now.UTC()
		cfg.Trades, cfg.Rebate, cfg.StartedAt, cfg.NextOpenAt, cfg.LastError = 0, decimal.Zero, &started, started, ""
	}
	if s.Bots == nil {
		s.Bots = map[string]*BotConfig{}
	}
	s.Bots[number] = &cfg
	return s.bot(number), s.save()
}

// updateBot changes runtime fields of a stored bot.
func (s *State) updateBot(number string, fn func(*BotConfig)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.Bots[number]; ok {
		fn(c)
		_ = s.save()
	}
}

// enabledBots returns copies of the bots that are on, by account number.
func (s *State) enabledBots() map[string]BotConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]BotConfig{}
	for n, c := range s.Bots {
		if c.Enabled {
			out[n] = s.bot(n)
		}
	}
	return out
}

// --- HTTP ---

type botRequest struct {
	Enabled     bool            `json:"enabled"`
	IntervalSec int             `json:"interval_sec"`
	HoldSec     int             `json:"hold_sec"`
	MinLots     decimal.Decimal `json:"min_lots"`
	MaxLots     decimal.Decimal `json:"max_lots"`
	Symbols     []string        `json:"symbols"`
	MaxOpen     int             `json:"max_open"`
	DropRate    int             `json:"drop_rate"`
}

func (b *Broker) getBot(w http.ResponseWriter, r *http.Request) {
	if _, err := b.state.AccountView(r.PathValue("number"), b.market.Quote); err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bot": b.state.Bot(r.PathValue("number"))})
}

func (b *Broker) putBot(w http.ResponseWriter, r *http.Request) {
	var req botRequest
	if !decode(w, r, &req) {
		return
	}
	b.saveBot(w, r.PathValue("number"), req)
}

func (b *Broker) saveBot(w http.ResponseWriter, number string, req botRequest) {
	cfg, err := b.state.SetBot(number, BotConfig{
		Enabled: req.Enabled, IntervalSec: req.IntervalSec, HoldSec: req.HoldSec, MinLots: req.MinLots,
		MaxLots: req.MaxLots, Symbols: req.Symbols, MaxOpen: req.MaxOpen, DropRate: req.DropRate,
	}, b.now())
	if err != nil {
		writeTradingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bot": cfg})
}

// --- tick ---

// runBots closes bot positions whose hold time is over, then opens new ones on due bots.
func (b *Broker) runBots(ctx context.Context) {
	now := b.now()
	for _, p := range b.state.OpenPositions() {
		if p.CloseAt == nil || now.Before(*p.CloseAt) {
			continue
		}
		cfg := b.state.Bot(p.AccountNumber)
		drop := cfg.DropRate > 0 && rand.IntN(100) < cfg.DropRate
		trade, _, err := b.closePosition(ctx, p.Ticket, CloseBot, drop)
		if err != nil {
			log.Printf("bot close %s: %v", p.Ticket, err)
			continue
		}
		b.state.updateBot(p.AccountNumber, func(c *BotConfig) {
			c.Trades++
			c.Rebate = c.Rebate.Add(trade.RebateAmount)
		})
	}

	for number, cfg := range b.enabledBotsDue(now) {
		symbol := cfg.Symbols[rand.IntN(len(cfg.Symbols))]
		side := SideBuy
		if rand.IntN(2) == 0 {
			side = SideSell
		}
		hold := time.Duration(float64(cfg.HoldSec)*(0.5+rand.Float64())) * time.Second
		_, err := b.state.OpenPosition(OrderRequest{
			AccountNumber: number, Symbol: symbol, Side: side, Lots: randomLots(cfg.MinLots, cfg.MaxLots),
			Bot: true, HoldFor: hold,
		}, b.market.Quote, now)
		msg := ""
		var te *TradingError
		if errors.As(err, &te) {
			msg = te.Code
		} else if err != nil {
			msg = err.Error()
		}
		b.state.updateBot(number, func(c *BotConfig) {
			c.NextOpenAt = now.Add(time.Duration(c.IntervalSec) * time.Second)
			c.LastError = msg
		})
	}
}

// enabledBotsDue returns bots that are on, past their next open time and under their open limit.
func (b *Broker) enabledBotsDue(now time.Time) map[string]BotConfig {
	open := map[string]int{}
	for _, p := range b.state.OpenPositions() {
		if p.Bot {
			open[p.AccountNumber]++
		}
	}
	due := map[string]BotConfig{}
	for n, c := range b.state.enabledBots() {
		if !now.Before(c.NextOpenAt) && open[n] < c.MaxOpen {
			due[n] = c
		}
	}
	return due
}

// randomLots picks min..max in 0.01 steps.
func randomLots(minL, maxL decimal.Decimal) decimal.Decimal {
	steps := maxL.Sub(minL).Mul(decimal.NewFromInt(100)).IntPart()
	return minL.Add(decimal.New(rand.Int64N(steps+1), -2))
}
