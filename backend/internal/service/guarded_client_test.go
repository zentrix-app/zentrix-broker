package service

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

func TestIsPublicAddr(t *testing.T) {
	for _, s := range []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "0.0.0.0", "100.64.0.1", "198.18.0.1",
		"224.0.0.1", "255.255.255.255", "240.0.0.1", "::", "::1", "fe80::1", "fc00::1", "ff02::1", "2002:7f00:1::1",
		"64:ff9b::7f00:1", "::127.0.0.1", "2001::1",
	} {
		if isPublicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s must be refused", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "8.8.8.8", "172.32.0.1", "2606:4700::1111"} {
		if !isPublicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s must be allowed", s)
		}
	}
	for _, a := range []string{"[::ffff:127.0.0.1]:443", "[::ffff:10.0.0.1]:443", "[fe80::1%en0]:443", "bad"} {
		if checkDialAddress(a, false) == nil {
			t.Errorf("%s must be refused", a)
		}
	}
	if checkDialAddress("127.0.0.1:9100", true) != nil || checkDialAddress("10.0.0.1:443", true) == nil {
		t.Error("local mode adds loopback only")
	}
}

func TestGuardedFetchNeverReachesLoopback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	f := HTTPFetcher{Guarded: NewGuardedClient(false)}
	// "localhost" is a public-looking name that resolves to loopback, as a rebinding answer would.
	for _, raw := range []string{srv.URL, "https://localhost:" + u.Port()} {
		_, err := f.Fetch(context.Background(), StatementSource{URL: raw, Token: "t", Guarded: true}, "2026-10-22")
		if err == nil || !strings.Contains(err.Error(), "refused non-public address") {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("the internal server was reached")
	}
	if _, err := (HTTPFetcher{}).Fetch(context.Background(), StatementSource{URL: srv.URL, Guarded: true}, "2026-10-22"); err == nil {
		t.Fatal("a guarded source must not use the plain client")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// fetchVia fetches start through a real client whose transport answers every request with a redirect to target,
// and returns the later requests as "url token".
func fetchVia(client *http.Client, guarded bool, start, target string) (followed []string, err error) {
	first := true
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if !first {
			followed = append(followed, r.URL.String()+" "+r.Header.Get("Authorization"))
		}
		first = false
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {target}}, Body: http.NoBody, Request: r}, nil
	})
	f := HTTPFetcher{Client: client, Guarded: client}
	_, err = f.Fetch(context.Background(), StatementSource{URL: start, Token: "secret", Guarded: guarded}, "2026-10-22")
	return followed, err
}

func TestTokenNeverFollowsARedirectToAnotherOrigin(t *testing.T) {
	const start = "https://api.broker.example/s"
	for _, guarded := range []bool{true, false} {
		client := func() *http.Client {
			if guarded {
				return NewGuardedClient(false)
			}
			return newPlainClient()
		}
		for name, target := range map[string]string{
			"other port":     "https://api.broker.example:8443/s",
			"subdomain":      "https://evil.api.broker.example/s",
			"other host":     "https://other.example/s",
			"downgrade":      "http://api.broker.example/s",
			"metadata":       "http://169.254.169.254/latest",
			"unicode host":   "https://apİ.broker.example/s",
			"with userinfo":  "https://user:pw@api.broker.example/s",
			"foreign scheme": "ftp://api.broker.example/s",
		} {
			if followed, err := fetchVia(client(), guarded, start, target); err == nil || len(followed) != 0 {
				t.Errorf("guarded=%v %s: followed %q, %v", guarded, name, followed, err)
			}
		}
		// Same origin, however it is spelled, still works up to the limit.
		for _, target := range []string{"/moved", "https://API.broker.example:443/moved"} {
			followed, err := fetchVia(client(), guarded, start, target)
			if len(followed) != maxRedirects || err == nil || !strings.Contains(err.Error(), "too many redirects") {
				t.Errorf("guarded=%v %s: followed %q, %v", guarded, target, followed, err)
			}
		}
	}
}

// The same attack over real sockets: another service on the same host, on another port.
func TestTokenNeverReachesAnotherPort(t *testing.T) {
	var leaked atomic.Value
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		leaked.Store("token: " + r.Header.Get("Authorization"))
	}))
	defer other.Close()
	broker := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer broker.Close()
	f := HTTPFetcher{Guarded: NewGuardedClient(true)}
	for _, guarded := range []bool{true, false} {
		_, err := f.Fetch(context.Background(), StatementSource{URL: broker.URL, Token: "secret", Guarded: guarded}, "2026-10-22")
		if err == nil || leaked.Load() != nil {
			t.Errorf("guarded=%v: other service received %v, %v", guarded, leaked.Load(), err)
		}
	}
}

func TestStatementURLsThatDialAnotherHostAreRefused(t *testing.T) {
	for _, raw := range []string{
		"https://api.fİnbroker.com/s", "https://api.f%C4%B0nbroker.com/s", "https://bro\u212aer.com/s", "https://finｂroker.com/s",
		"https://finbroker。com/s", "https://user:pw@finbroker.com/s", "https://user@finbroker.com/s", "https://finbroker.com/s#f",
		"https://[fe80::1%25en0]/s", "https://finbroker.com:0443/s", "https://finbroker.com:99999/s", "https:finbroker.com",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if ValidateGuardedURL(u, false) == nil || ValidateGuardedURL(u, true) == nil {
			t.Errorf("%s accepted", raw)
		}
		for _, guarded := range []bool{true, false} {
			var dialled []string
			c := &http.Client{Transport: &http.Transport{DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
				dialled = append(dialled, addr)
				return nil, errors.New("stop")
			}}}
			_, err := (HTTPFetcher{Client: c, Guarded: c}).Fetch(context.Background(), StatementSource{URL: raw, Guarded: guarded}, "2026-10-22")
			if err == nil || len(dialled) != 0 {
				t.Errorf("guarded=%v %s dialled %v", guarded, raw, dialled)
			}
		}
	}
	for _, raw := range []string{"https://xn--finbroker-6jf.com/s", "https://API.Broker-1.example:8443/s?x=1", "https://[2606:4700::1111]/s"} {
		if u, err := url.Parse(raw); err != nil || ValidateGuardedURL(u, false) != nil {
			t.Errorf("%s refused", raw)
		}
	}
}

func TestAutoPullFlagStopsOnlyTheSchedule(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		st := statement(nil, nil)
		st.StatementDate = r.URL.Query().Get("date")
		_ = json.NewEncoder(w).Encode(st)
	}))
	defer srv.Close()
	p, _, _ := newTestProcessor()
	on, flagErr := false, error(nil)
	puller := &StatementPuller{
		Sources:   staticSources{"exness": {Code: "exness", TenantID: exness, URL: srv.URL, Token: "t"}},
		Fetcher:   HTTPFetcher{},
		Processor: p,
		AutoPull:  func(context.Context, uuid.UUID) (bool, error) { return on, flagErr },
	}
	puller.RunOnce(context.Background())
	on, flagErr = true, errors.New("db down")
	puller.RunOnce(context.Background())
	if hits.Load() != 0 {
		t.Fatal("a scheduled pull ran while the flag was off or unreadable")
	}
	if _, err := puller.PullNow(context.Background(), exness, "exness", "2026-10-20"); err != nil || hits.Load() != 1 {
		t.Fatalf("manual pull must ignore the flag: %v", err)
	}
	flagErr = nil
	puller.RunOnce(context.Background())
	if hits.Load() < 2 {
		t.Fatal("scheduled pull must run once the flag is on")
	}
}

func TestPullRefusesAnotherTenant(t *testing.T) {
	p, _, _ := newTestProcessor()
	puller := &StatementPuller{Sources: staticSources{"exness": {Code: "exness", TenantID: exness}}, Fetcher: HTTPFetcher{}, Processor: p}
	if _, err := puller.PullNow(context.Background(), uuid.New(), "exness", "2026-10-20"); !errors.Is(err, ErrBrokerChanged) {
		t.Fatalf("got %v", err)
	}
	if _, err := puller.PullNow(context.Background(), exness, "exness", "0000-01-01"); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("got %v", err)
	}
}
