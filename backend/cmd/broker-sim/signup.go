package main

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

const maxNameLength = 100

// Register opens a customer account for a verified email: a client and his first MT5 account with the usual deposit. An
// email that already has a client gets that one back, with isNew false.
func (s *State) Register(email, name string, now time.Time) (c Client, acc *brokerv1.AccountUpsert, isNew bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, old := range s.Clients {
		if strings.EqualFold(old.Email, email) {
			return *old, nil, false, nil
		}
	}
	c = Client{ClientID: "zb-" + randomHex(8), Email: email, EmailVerified: true, Name: name}
	s.Clients[c.ClientID] = &c
	if acc, err = s.openAccount(c.ClientID, brokerv1.PlatformMT5, contracts.CurrencyUSD, now); err != nil {
		delete(s.Clients, c.ClientID)
		return Client{}, nil, false, err
	}
	s.markUndelivered(c.ClientID)
	return c, acc, true, s.save()
}

// cleanName is the name as shown everywhere: one line of printable text.
func cleanName(raw string) (string, error) {
	name := strings.Join(strings.Fields(raw), " ")
	if n := len([]rune(name)); n < 2 || n > maxNameLength || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", errors.New("Tên cần từ 2 đến 100 ký tự.")
	}
	return name, nil
}

// announce tells Zentrix about a new customer in the background: signing in must not wait for it, and the daily statement
// repeats every client and account.
func (b *Broker) announce(c Client, acc *brokerv1.AccountUpsert) {
	events := []brokerv1.WebhookEvent{b.event(brokerv1.EventClientUpsert, c.upsert()), b.event(brokerv1.EventAccountUpsert, acc)}
	b.background.Go(func() { b.push(withSource(context.Background(), "signup"), events) })
}
