package main

import (
	"errors"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts"
)

// Instrument is a tradable symbol of the simulated broker.
type Instrument struct {
	Symbol       string
	Digits       int32
	ContractSize decimal.Decimal
	Spread       float64 // in price units
	Base         float64 // price the walk reverts to
	StepVol      float64 // relative sigma per market step
	QuoteJPY     bool    // profit is in JPY and converted at the close price
}

// Leverage applied to every account (margin = notional / leverage).
const Leverage = 100

// marketStep is how often the price walk advances.
const marketStep = 500 * time.Millisecond

var instruments = []Instrument{
	{Symbol: "XAUUSD", Digits: 2, ContractSize: decimal.NewFromInt(100), Spread: 0.35, Base: 2650.50, StepVol: 0.00004},
	{Symbol: "EURUSD", Digits: 5, ContractSize: decimal.NewFromInt(100000), Spread: 0.00008, Base: 1.05420, StepVol: 0.00002},
	{Symbol: "GBPUSD", Digits: 5, ContractSize: decimal.NewFromInt(100000), Spread: 0.00012, Base: 1.26700, StepVol: 0.000025},
	{Symbol: "USDJPY", Digits: 3, ContractSize: decimal.NewFromInt(100000), Spread: 0.014, Base: 151.850, StepVol: 0.00002, QuoteJPY: true},
	{Symbol: "BTCUSD", Digits: 2, ContractSize: decimal.NewFromInt(1), Spread: 32.5, Base: 96420, StepVol: 0.00012},
	{Symbol: "US30", Digits: 1, ContractSize: decimal.NewFromInt(1), Spread: 2.5, Base: 43912.4, StepVol: 0.00003},
}

func instrument(symbol string) (Instrument, bool) {
	for _, in := range instruments {
		if in.Symbol == symbol {
			return in, true
		}
	}
	return Instrument{}, false
}

// Quote is the live price of one symbol.
type Quote struct {
	Symbol string          `json:"symbol"`
	Bid    decimal.Decimal `json:"bid"`
	Ask    decimal.Decimal `json:"ask"`
	Digits int32           `json:"digits"`
	// ChangePct is the change since the simulator started, in percent.
	ChangePct decimal.Decimal `json:"change_pct"`
	Time      time.Time       `json:"time"`
}

// Candle is one OHLC bar; Time is the bar open in unix seconds.
type Candle struct {
	Time  int64   `json:"time"`
	Open  float64 `json:"open"`
	High  float64 `json:"high"`
	Low   float64 `json:"low"`
	Close float64 `json:"close"`
}

// Market keeps an in-memory random walk per symbol; prices are not persisted.
type Market struct {
	mu    sync.Mutex
	bid   map[string]float64
	start map[string]float64
	now   func() time.Time
	rnd   *rand.Rand
}

func NewMarket(now func() time.Time) *Market {
	m := &Market{bid: map[string]float64{}, start: map[string]float64{}, now: now, rnd: rand.New(rand.NewPCG(uint64(now().UnixNano()), 7))}
	for _, in := range instruments {
		m.bid[in.Symbol], m.start[in.Symbol] = in.Base, in.Base
	}
	return m
}

// Step advances every symbol by one random step with mild mean reversion.
func (m *Market) Step() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, in := range instruments {
		p := m.bid[in.Symbol]
		drift := (in.Base - p) / in.Base * 0.002
		m.bid[in.Symbol] = p * math.Exp(drift+m.rnd.NormFloat64()*in.StepVol)
	}
}

func (m *Market) Quote(symbol string) (Quote, bool) {
	in, ok := instrument(symbol)
	if !ok {
		return Quote{}, false
	}
	m.mu.Lock()
	bid, start := m.bid[symbol], m.start[symbol]
	m.mu.Unlock()
	return Quote{
		Symbol:    symbol,
		Bid:       decimal.NewFromFloat(bid).Round(in.Digits),
		Ask:       decimal.NewFromFloat(bid + in.Spread).Round(in.Digits),
		Digits:    in.Digits,
		ChangePct: decimal.NewFromFloat((bid - start) / start * 100).Round(2),
		Time:      m.now().UTC(),
	}, true
}

func (m *Market) Quotes() []Quote {
	out := make([]Quote, 0, len(instruments))
	for _, in := range instruments {
		q, _ := m.Quote(in.Symbol)
		out = append(out, q)
	}
	return out
}

// Timeframes accepted by Candles, in seconds.
var timeframes = map[string]int64{"M1": 60, "M5": 300, "M15": 900, "H1": 3600, "H4": 14400, "D1": 86400}

var errBadCandleQuery = errors.New("unknown symbol or timeframe")

// Candles synthesises a history that ends at the current bid. The shape is
// seeded by symbol+timeframe so reloading the chart looks the same.
func (m *Market) Candles(symbol, tf string, limit int) ([]Candle, error) {
	in, ok := instrument(symbol)
	secs, okTF := timeframes[tf]
	if !ok || !okTF {
		return nil, errBadCandleQuery
	}
	if limit <= 0 || limit > 1000 {
		limit = 300
	}
	q, _ := m.Quote(symbol)
	last, _ := q.Bid.Float64()

	h := fnv.New64a()
	_, _ = h.Write([]byte(symbol + tf))
	rnd := rand.New(rand.NewPCG(h.Sum64(), 11))
	barVol := in.StepVol * math.Sqrt(float64(secs)/marketStep.Seconds())

	bucket := m.now().Unix() / secs * secs
	out := make([]Candle, limit)
	closePrice := last
	for i := limit - 1; i >= 0; i-- {
		open := closePrice * math.Exp(-rnd.NormFloat64()*barVol)
		wick := math.Abs(closePrice-open) + closePrice*barVol*rnd.Float64()*0.6
		out[i] = Candle{
			Time:  bucket - int64(limit-1-i)*secs,
			Open:  round(open, in.Digits),
			Close: round(closePrice, in.Digits),
			High:  round(math.Max(open, closePrice)+wick*rnd.Float64(), in.Digits),
			Low:   round(math.Min(open, closePrice)-wick*rnd.Float64(), in.Digits),
		}
		closePrice = open
	}
	return out, nil
}

func round(v float64, digits int32) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(v*p) / p
}

// usdToAccount converts a USD amount into the account currency (100 USC = 1 USD).
func usdToAccount(usd decimal.Decimal, currency string) decimal.Decimal {
	if currency == contracts.CurrencyUSC {
		return usd.Mul(decimal.NewFromInt(100))
	}
	return usd
}

// profitOf is the P/L of a position closed at price, in the account currency.
func profitOf(in Instrument, side string, lots, open, price decimal.Decimal, currency string) decimal.Decimal {
	diff := price.Sub(open)
	if side == SideSell {
		diff = diff.Neg()
	}
	pl := diff.Mul(in.ContractSize).Mul(lots)
	if in.QuoteJPY && price.IsPositive() {
		pl = pl.Div(price)
	}
	return usdToAccount(pl, currency).Round(2)
}

// marginOf is the margin a position holds, in the account currency.
func marginOf(in Instrument, lots, price decimal.Decimal, currency string) decimal.Decimal {
	notional := lots.Mul(in.ContractSize)
	if !in.QuoteJPY {
		notional = notional.Mul(price)
	}
	return usdToAccount(notional.Div(decimal.NewFromInt(Leverage)), currency).Round(2)
}
