package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestControlsNeedTheOperatorToken(t *testing.T) {
	const token = "operator-token-for-tests-0123456789"
	h := newHarness(t)
	serve := func(adminToken string, open bool) http.Handler {
		b := &Broker{state: h.state, statementToken: "tok", adminToken: adminToken, openControls: open, http: h.zentrix.Client(), now: time.Now}
		mux := http.NewServeMux()
		b.Register(mux)
		return mux
	}
	call := func(s http.Handler, method, path, auth string) int {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec.Code
	}
	locked := serve(token, false)
	for _, route := range []string{
		"GET /sim/state", "GET /sim/config", "PUT /sim/config", "GET /sim/webhooks", "GET /sim/statements", "GET /sim/payouts",
		"POST /sim/seed", "POST /sim/trades", "POST /sim/clawbacks", "POST /sim/push-all", "PUT /sim/balances", "POST /sim/positions",
		"PUT /sim/clients/x/wallet", "POST /sim/clients/x/payouts", "GET /%73im/state", "GET /sim/not-a-route",
	} {
		method, path, _ := strings.Cut(route, " ")
		for _, auth := range []string{"", token, "Bearer ", "Bearer wrong", "Bearer tok"} {
			if got := call(locked, method, path, auth); got != http.StatusUnauthorized {
				t.Errorf("%s with %q: %d, want 401", route, auth, got)
			}
		}
		if got := call(serve("", false), method, path, "Bearer "); got != http.StatusServiceUnavailable {
			t.Errorf("%s without a configured token: %d, want 503", route, got)
		}
	}
	if got := call(locked, "GET", "/sim/state", "Bearer "+token); got != http.StatusOK {
		t.Errorf("operator: %d, want 200", got)
	}
	if got := call(serve("", true), "GET", "/sim/state", ""); got != http.StatusOK {
		t.Errorf("open local controls: %d, want 200", got)
	}
	if got := call(locked, "GET", "/statements", "Bearer "+token); got != http.StatusUnauthorized {
		t.Errorf("the operator token opened /statements: %d", got)
	}
	if checkAdminToken("short") == nil || checkAdminToken("") != nil || checkAdminToken(token) != nil {
		t.Error("checkAdminToken accepts a short token or refuses a good one")
	}
}
