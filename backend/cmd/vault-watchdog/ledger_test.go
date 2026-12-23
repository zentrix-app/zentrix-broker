package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLedgerSendsTheOperatorTokenToThisMachineOnly(t *testing.T) {
	sim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = w.Write([]byte(`{"payouts":[]}`))
	}))
	defer sim.Close()
	if _, err := newHTTPLedger([]string{sim.URL}, "secret").Payouts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := newHTTPLedger([]string{sim.URL}, "").Payouts(context.Background()); err == nil {
		t.Fatal("a refused ledger must be an error, not an empty ledger")
	}
	remote := newHTTPLedger([]string{"https://ledger.example.com/payouts"}, "secret")
	remote.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token left this machine")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"payouts":[]}`))}, nil
	})
	if _, err := remote.Payouts(context.Background()); err != nil {
		t.Fatal(err)
	}
}
