package service

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
)

// batch collects the outcome of a statement, CSV or webhook. A statement or CSV runs inside one transaction.
//
// Lock order: broker_clients by client_id, then trading_accounts by account_number. Every batch follows it. A webhook
// commits its clients first and then holds at most one row, so no two writers can wait for each other.
//
// A rejected line fails validation before any SQL runs; an SQL error always fails the whole batch.
type batch struct {
	p        *Processor
	tenantID uuid.UUID
	res      *Result
	accounts map[string]*entity.TradingAccount
	log      *ingestLog
	// treeChanged is set once a client line changed the rebate tree.
	treeChanged bool
}

func (p *Processor) newBatch(tenantID uuid.UUID) *batch {
	return &batch{p: p, tenantID: tenantID, res: &Result{}, accounts: map[string]*entity.TradingAccount{}, log: newIngestLog()}
}

func (b *batch) line(kind, ref string, line any, err error) error {
	return b.record(entity.LineKey{Kind: strings.ToUpper(kind), Ref: ref}, kind, ref, line, err)
}

// record counts and logs a line result, reported to the sender as kind and ref; only infrastructure errors are returned.
func (b *batch) record(key entity.LineKey, kind, ref string, line any, err error) error {
	switch {
	case err == nil:
		b.res.Accepted++
		b.log.accept(key)
		return nil
	case isInfra(err):
		return err
	default:
		b.res.reject(kind, ref, err)
		return b.log.refuse(key, line, err)
	}
}

func (b *batch) statement(ctx context.Context, st *entity.Statement) error {
	reportedAt, err := entity.ParseStatementDate(st.StatementDate)
	if err != nil {
		return err
	}
	// A broker east of UTC may send tomorrow's statement; its lines hold from now, not from a future midnight.
	if now := b.p.now(); reportedAt.After(now) {
		reportedAt = now
	}
	clients := slices.Clone(st.Clients)
	slices.SortStableFunc(clients, func(x, y entity.ClientUpsert) int { return strings.Compare(x.ClientID, y.ClientID) })
	for _, c := range clients {
		if err := b.line("client", c.ClientID, c, b.client(ctx, c, reportedAt)); err != nil {
			return err
		}
	}
	if err := b.emitTreeChanged(ctx); err != nil {
		return err
	}
	if err := b.resolveAccounts(ctx, st.Accounts, st.Trades, st.Clawbacks); err != nil {
		return err
	}

	msgs, err := b.tradeMessages(st.Trades)
	if err != nil {
		return err
	}
	for _, c := range st.Clawbacks {
		msg, err := b.p.clawbackMessage(b.tenantID, b.accounts[c.AccountNumber], c, st.StatementDate)
		if err = b.line("clawback", c.ID(st.StatementDate), c, err); err != nil {
			return err
		}
		if msg != nil {
			b.log.amount(entity.LineKey{Kind: entity.LineClawback, Ref: c.ID(st.StatementDate)}, c.Amount, c.Currency)
			msgs = append(msgs, msg)
		}
	}
	return b.p.emit(ctx, msgs)
}

func (b *batch) csv(ctx context.Context, trades []entity.TradeLine) error {
	trades, err := b.defaultCurrency(ctx, trades)
	if err != nil {
		return err
	}
	if err := b.resolveAccounts(ctx, nil, trades, nil); err != nil {
		return err
	}
	msgs, err := b.tradeMessages(trades)
	if err != nil {
		return err
	}
	return b.p.emit(ctx, msgs)
}

// defaultCurrency reads lines without a currency as USD. It refuses those of an account nobody described yet: that may be
// a cent account, and the line would fix its currency for good.
func (b *batch) defaultCurrency(ctx context.Context, trades []entity.TradeLine) ([]entity.TradeLine, error) {
	known := map[string]bool{}
	kept := make([]entity.TradeLine, 0, len(trades))
	for _, t := range trades {
		if t.RebateCurrency == "" {
			t.RebateCurrency = contracts.CurrencyUSD
			if _, asked := known[t.AccountNumber]; !asked && t.Validate() == nil {
				acc, err := b.p.store.FindAccount(ctx, b.tenantID, t.AccountNumber)
				if err != nil {
					return nil, infra(err)
				}
				known[t.AccountNumber] = acc != nil
			}
			if found, asked := known[t.AccountNumber]; asked && !found {
				t.RebateCurrency = ""
				if err := b.line("trade", t.Ticket, t, ErrCurrencyMissing); err != nil {
					return nil, err
				}
				continue
			}
		}
		kept = append(kept, t)
	}
	return kept, nil
}

// tradeMessages keeps the broker's line order; accounts are already resolved.
func (b *batch) tradeMessages(trades []entity.TradeLine) ([]*database.OutboxMessage, error) {
	msgs := make([]*database.OutboxMessage, 0, len(trades))
	for _, t := range trades {
		msg, err := b.p.tradeMessage(b.tenantID, b.accounts[t.AccountNumber], t)
		if err = b.line("trade", t.Ticket, t, err); err != nil {
			return nil, err
		}
		if msg != nil {
			b.log.amount(entity.LineKey{Kind: entity.LineTrade, Ref: t.Ticket}, t.RebateAmount, t.RebateCurrency)
			msgs = append(msgs, msg)
		}
	}
	return msgs, nil
}

// resolveAccounts visits every account once, in account_number order, and does all its writes there.
func (b *batch) resolveAccounts(ctx context.Context, upserts []entity.AccountUpsert, trades []entity.TradeLine, clawbacks []entity.ClawbackLine) error {
	type lines struct {
		upserts []entity.AccountUpsert
		trades  []entity.TradeLine
		valid   bool // some valid line names this account, so it is safe to query
	}
	byNumber := map[string]*lines{}
	at := func(number string) *lines {
		l, ok := byNumber[number]
		if !ok {
			l = &lines{}
			byNumber[number] = l
		}
		return l
	}
	for _, a := range upserts {
		l := at(a.AccountNumber)
		l.upserts = append(l.upserts, a)
		l.valid = l.valid || a.Validate() == nil
	}
	for _, t := range trades {
		if t.Validate() == nil {
			l := at(t.AccountNumber)
			l.trades = append(l.trades, t)
			l.valid = true
		}
	}
	for _, c := range clawbacks {
		if c.Validate() == nil {
			at(c.AccountNumber).valid = true
		}
	}

	numbers := make([]string, 0, len(byNumber))
	for number := range byNumber {
		numbers = append(numbers, number)
	}
	slices.Sort(numbers)
	for _, number := range numbers {
		l := byNumber[number]
		for _, a := range l.upserts {
			bound, err := b.p.applyAccount(ctx, b.tenantID, a)
			if bound {
				b.bind(number, a.ClientID)
			}
			if err = b.line("account", number, a, err); err != nil {
				return err
			}
		}
		if !l.valid {
			continue
		}
		acc, err := b.p.store.FindAccount(ctx, b.tenantID, number)
		if err != nil {
			return infra(err)
		}
		for _, t := range l.trades {
			var bound bool
			acc, bound, err = b.p.resolveAccount(ctx, b.tenantID, acc, t)
			if err != nil && isInfra(err) {
				return err
			}
			if bound {
				b.bind(number, *acc.ExternalClientID)
			}
			if err == nil {
				break
			}
		}
		b.accounts[number] = acc
	}
	return nil
}

func (b *batch) bind(number, clientID string) {
	b.res.Bindings = append(b.res.Bindings, AccountBinding{AccountNumber: number, ClientID: clientID})
}
