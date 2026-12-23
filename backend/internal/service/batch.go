package service

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-broker/internal/entity"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
)

// batch applies a statement or CSV inside one transaction.
//
// Lock order: broker_clients by client_id, then trading_accounts by account_number. Every batch follows it and a
// webhook event holds at most one of these rows, so no two writers can wait for each other.
//
// A rejected line fails validation before any SQL runs; an SQL error always fails the whole batch.
type batch struct {
	p        *Processor
	tenantID uuid.UUID
	res      *Result
	accounts map[string]*entity.TradingAccount
}

func (p *Processor) newBatch(tenantID uuid.UUID) *batch {
	return &batch{p: p, tenantID: tenantID, res: &Result{}, accounts: map[string]*entity.TradingAccount{}}
}

// line counts a line result; only infrastructure errors are returned.
func (b *batch) line(kind, ref string, err error) error {
	switch {
	case err == nil:
		b.res.Accepted++
	case isInfra(err):
		return err
	default:
		b.res.reject(kind, ref, err)
	}
	return nil
}

func (b *batch) statement(ctx context.Context, st *entity.Statement) error {
	reportedAt, err := entity.ParseStatementDate(st.StatementDate)
	if err != nil {
		return err
	}
	clients := slices.Clone(st.Clients)
	slices.SortStableFunc(clients, func(x, y entity.ClientUpsert) int { return strings.Compare(x.ClientID, y.ClientID) })
	for _, c := range clients {
		if err := b.line("client", c.ClientID, b.p.client(ctx, b.tenantID, c, reportedAt)); err != nil {
			return err
		}
	}
	if err := b.resolveAccounts(ctx, st.Accounts, st.Trades, st.Clawbacks); err != nil {
		return err
	}

	msgs := b.tradeMessages(st.Trades)
	for _, c := range st.Clawbacks {
		msg, err := b.p.clawbackMessage(b.tenantID, b.accounts[c.AccountNumber], c, st.StatementDate)
		if err = b.line("clawback", c.ID(st.StatementDate), err); err != nil {
			return err
		}
		if msg != nil {
			msgs = append(msgs, msg)
		}
	}
	return b.p.emit(ctx, msgs)
}

func (b *batch) csv(ctx context.Context, trades []entity.TradeLine) error {
	if err := b.resolveAccounts(ctx, nil, trades, nil); err != nil {
		return err
	}
	return b.p.emit(ctx, b.tradeMessages(trades))
}

// tradeMessages keeps the broker's line order; accounts are already resolved.
func (b *batch) tradeMessages(trades []entity.TradeLine) []*database.OutboxMessage {
	msgs := make([]*database.OutboxMessage, 0, len(trades))
	for _, t := range trades {
		msg, err := b.p.tradeMessage(b.tenantID, b.accounts[t.AccountNumber], t)
		if err != nil {
			b.res.reject("trade", t.Ticket, err)
			continue
		}
		b.res.Accepted++
		msgs = append(msgs, msg)
	}
	return msgs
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
			if err = b.line("account", number, err); err != nil {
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
