package main

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLedgerRefusalIsAnError(t *testing.T) {
	sim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/sim/payouts", http.StatusFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = w.Write([]byte(`{"payouts":[]}`))
	}))
	defer sim.Close()
	for _, tc := range []struct {
		path, token string
		ok          bool
	}{{"/sim/payouts", "secret", true}, {"/sim/payouts", "", false}, {"/moved", "secret", false}} {
		l, err := newHTTPLedger(sim.URL+tc.path, "", tc.token)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.Payouts(context.Background()); (err == nil) != tc.ok {
			t.Errorf("%s with token %q: %v", tc.path, tc.token, err)
		}
	}
}

func TestLedgerTokensStayWithTheirService(t *testing.T) {
	const (
		sim    = "http://127.0.0.1:9100/sim/payouts"
		payout = "http://127.0.0.1:8000/api/v1/payouts/service/ledger"
		remote = "https://ledger.example.com/sim/payouts"
	)
	for name, tc := range map[string]struct {
		urls, tokens string
		want         map[string]string
	}{
		"default":            {sim, "", map[string]string{sim: "Bearer sim-token"}},
		"no tokens":          {sim + "," + payout + "," + remote, "", map[string]string{sim: "Bearer sim-token", payout: "", remote: ""}},
		"own token per url":  {sim + ", " + payout, ",payout-token", map[string]string{sim: "Bearer sim-token", payout: "Bearer payout-token"}},
		"explicit sim token": {payout + "," + sim, "payout-token,other", map[string]string{sim: "Bearer other", payout: "Bearer payout-token"}},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := newHTTPLedger(tc.urls, tc.tokens, "sim-token")
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			l.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				got[r.URL.String()] = r.Header.Get("Authorization")
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"payouts":[]}`))}, nil
			})
			if _, err := l.Payouts(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(got, tc.want) {
				t.Fatalf("sent %v, want %v", got, tc.want)
			}
		})
	}
	if _, err := newHTTPLedger(sim+","+payout, "payout-token", "sim-token"); err == nil {
		t.Fatal("a token list that does not line up with the urls must stop the watchdog")
	}
}
