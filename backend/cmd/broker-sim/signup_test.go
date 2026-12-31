package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts/brokerv1"
)

// visitor is one browser: it keeps its cookies and does not follow redirects.
type visitor struct {
	*emailHarness
	http *http.Client
}

func (h *emailHarness) visitor() *visitor {
	jar, _ := cookiejar.New(nil)
	return &visitor{h, &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (v *visitor) form(t *testing.T, path string, fields url.Values) (int, string, string) {
	t.Helper()
	resp, err := v.http.PostForm(v.sim.URL+path, fields)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header.Get("Location")
}

func (v *visitor) api(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, v.sim.URL+path, bytes.NewReader(raw))
	resp, err := v.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func oidcFields() url.Values {
	return url.Values{
		"oidc_client_id": {"zentrix-local"}, "redirect_uri": {testRedirect}, "response_type": {"code"},
		"state": {"s"}, "code_challenge": {"c"}, "code_challenge_method": {"S256"},
	}
}

func with(fields url.Values, extra ...string) url.Values {
	out := url.Values{}
	for k, v := range fields {
		out[k] = v
	}
	for i := 0; i < len(extra); i += 2 {
		out.Set(extra[i], extra[i+1])
	}
	return out
}

// codeStep asks for a code and enters it, which is the whole sign-in of somebody who has an account.
func (v *visitor) codeStep(t *testing.T, path string, fields url.Values, email string) (id string, status int, body, location string) {
	t.Helper()
	status, body, _ = v.form(t, path, with(fields, "email", email))
	m := loginIDPattern.FindStringSubmatch(body)
	if status != http.StatusOK || m == nil {
		t.Fatalf("no code for %s: %d", email, status)
	}
	status, body, location = v.form(t, path, with(fields, "login_id", m[1], "code", v.code(t).code))
	return m[1], status, body, location
}

// signUp registers a new email on the broker's own site and returns its account number.
func (v *visitor) signUp(t *testing.T, email, name string) string {
	t.Helper()
	id, status, body, _ := v.codeStep(t, "/login", nil, email)
	if status != http.StatusOK || !strings.Contains(body, `name="name"`) {
		t.Fatalf("a new email must be asked for a name: %d", status)
	}
	if status, _, loc := v.form(t, "/login", url.Values{"login_id": {id}, "name": {name}}); status != http.StatusSeeOther || loc != "/" {
		t.Fatalf("sign-up: %d %s", status, loc)
	}
	_, st := v.api(t, http.MethodGet, "/my/state", nil)
	accounts := st["accounts"].(map[string]any)
	for number := range accounts {
		return number
	}
	t.Fatal("no account was opened")
	return ""
}

func TestSignUpOpensAFundedAccount(t *testing.T) {
	h := newEmailHarness(t)
	v := h.visitor()
	if status, _ := v.api(t, http.MethodGet, "/my/state", nil); status != http.StatusUnauthorized {
		t.Fatalf("before signing in: %d", status)
	}
	number := v.signUp(t, "New.Trader@Example.com", "  Trần   Thị B ")

	_, st := v.api(t, http.MethodGet, "/my/state", nil)
	if len(st["clients"].(map[string]any)) != 1 || st["balances"].(map[string]any)[number] != "10000000" {
		t.Fatalf("state %v", st)
	}
	c, ok := h.state.ClientByEmail("new.trader@example.com")
	if !ok || c.Name != "Trần Thị B" || !c.EmailVerified {
		t.Fatalf("client %+v", c)
	}
	acc, _ := h.state.Account(number)
	if acc.ClientID != c.ClientID || acc.Platform != "MT5" || acc.Currency != "USD" {
		t.Fatalf("account %+v", acc)
	}
	// Zentrix hears of both, now and in the daily statement.
	deadline := time.Now().Add(2 * time.Second)
	for {
		log := h.broker.deliveries().latest(5)
		if len(log) > 0 && log[0].Source == "signup" && log[0].Outcome == DeliveryOK && len(log[0].EventTypes) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("webhook not delivered: %+v", log)
		}
		time.Sleep(5 * time.Millisecond)
	}
	raw, err := os.ReadFile(h.state.path)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(h.sim.URL)
	for _, ck := range v.http.Jar.Cookies(u) {
		if strings.Contains(string(raw), ck.Value) {
			t.Fatal("the state file holds a usable session token")
		}
	}
}

func TestSignUpThroughZentrixThenOneClick(t *testing.T) {
	h := newEmailHarness(t)
	v := h.visitor()
	id, status, body, _ := v.codeStep(t, "/authorize", oidcFields(), "sso@example.com")
	if status != http.StatusOK || !strings.Contains(body, `name="name"`) {
		t.Fatalf("name step: %d", status)
	}
	status, _, loc := v.form(t, "/authorize", with(oidcFields(), "login_id", id, "name", "Lê Văn C"))
	back, _ := url.Parse(loc)
	c, _ := h.state.ClientByEmail("sso@example.com")
	if ac := h.idp.codes[back.Query().Get("code")]; status != http.StatusFound || ac == nil || ac.sub != c.ClientID || back.Query().Get("state") != "s" {
		t.Fatalf("sign-up must return to Zentrix signed in: %d %s", status, loc)
	}

	// The next time the broker knows him: one button, no email.
	q := with(oidcFields(), "client_id", "zentrix-local")
	resp, err := v.http.Get(h.sim.URL + "/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(page), "Lê Văn C") {
		t.Fatalf("GET must ask first, never sign in by itself: %d", resp.StatusCode)
	}
	if status, _, loc := v.form(t, "/authorize", with(oidcFields(), "continue", c.ClientID)); status != http.StatusFound || !strings.HasPrefix(loc, testRedirect) {
		t.Fatalf("continue: %d %s", status, loc)
	}
	// A page that still shows somebody else does not sign this one in.
	if status, body, loc := v.form(t, "/authorize", with(oidcFields(), "continue", "sim-lan")); status != http.StatusConflict || loc != "" || !strings.Contains(body, "Lê Văn C") {
		t.Fatalf("continue as somebody else: %d %s", status, loc)
	}
	// Someone else on the same computer can still use his own email.
	if status, body, _ := v.form(t, "/authorize", with(oidcFields(), "other", "1")); status != http.StatusOK || !strings.Contains(body, `name="email"`) {
		t.Fatalf("another account: %d", status)
	}
	if _, status, _, loc := v.codeStep(t, "/authorize", oidcFields(), "lan@example.com"); status != http.StatusFound || !strings.HasPrefix(loc, testRedirect) {
		t.Fatalf("switching accounts: %d %s", status, loc)
	}
	if _, st := v.api(t, http.MethodGet, "/my/state", nil); st["clients"].(map[string]any)["sim-lan"] == nil {
		t.Fatalf("now signed in as %v", st["clients"])
	}
}

func TestSignUpNeedsTheCodeAndAName(t *testing.T) {
	h := newEmailHarness(t)
	v := h.visitor()
	status, body, _ := v.form(t, "/login", url.Values{"email": {"x@example.com"}})
	id := loginIDPattern.FindStringSubmatch(body)[1]
	sent := h.code(t)
	if status, _, _ = v.form(t, "/login", url.Values{"login_id": {id}, "name": {"No Code"}}); status != http.StatusUnauthorized {
		t.Fatalf("a name without the code: %d", status)
	}
	v.form(t, "/login", url.Values{"login_id": {id}, "code": {sent.code}})
	for _, bad := range []string{"", " a ", strings.Repeat("x", maxNameLength+1), "a\x00bc"} {
		if status, _, _ := v.form(t, "/login", url.Values{"login_id": {id}, "name": {bad}}); status != http.StatusBadRequest {
			t.Errorf("name %q: %d", bad, status)
		}
	}
	if status, body, _ := v.form(t, "/login", url.Values{"login_id": {id}, "name": {`<b>x`}}); status != http.StatusSeeOther {
		t.Fatalf("a name is text: %d %s", status, body)
	}
	if _, body, _ := v.form(t, "/login", nil); strings.Contains(body, "<b>x") || !strings.Contains(body, "&lt;b&gt;x") {
		t.Fatal("the name must be escaped")
	}
	if status, _, _ := h.visitor().form(t, "/login", url.Values{"login_id": {id}, "name": {"Again"}}); status != http.StatusUnauthorized {
		t.Fatalf("a sign-up works once: %d", status)
	}
	n := 0
	for _, c := range h.state.ClientList() {
		if c.Email == "x@example.com" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d clients for one email", n)
	}
}

func TestCustomersReachOnlyTheirOwnAccounts(t *testing.T) {
	h := newEmailHarness(t)
	a, b := h.visitor(), h.visitor()
	mine, his := a.signUp(t, "a@example.com", "An An"), b.signUp(t, "b@example.com", "Binh Binh")
	order := func(number string) map[string]any {
		return map[string]any{"account_number": number, "symbol": "XAUUSD", "side": "BUY", "lots": "1.00"}
	}
	status, out := b.api(t, http.MethodPost, "/my/positions", order(his))
	if status != http.StatusOK {
		t.Fatalf("own order: %d %v", status, out)
	}
	ticket := out["position"].(map[string]any)["ticket"].(string)
	bot := map[string]any{"enabled": true, "interval_sec": 10, "hold_sec": 30, "min_lots": "0.01", "max_lots": "0.02", "symbols": []string{"XAUUSD"}, "max_open": 1, "drop_rate": 100}

	for name, try := range map[string]func() (int, map[string]any){
		"see":   func() (int, map[string]any) { return a.api(t, http.MethodGet, "/my/accounts/"+his, nil) },
		"trade": func() (int, map[string]any) { return a.api(t, http.MethodPost, "/my/positions", order(his)) },
		"close": func() (int, map[string]any) { return a.api(t, http.MethodPost, "/my/positions/"+ticket+"/close", nil) },
		"bot":   func() (int, map[string]any) { return a.api(t, http.MethodPut, "/my/accounts/"+his+"/bot", bot) },
	} {
		if status, out := try(); status != http.StatusNotFound {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
	status, closed := b.api(t, http.MethodPost, "/my/positions/"+ticket+"/close", nil)
	if status != http.StatusOK {
		t.Fatalf("own close: %d %v", status, closed)
	}
	if _, err := h.state.AddClawback(ticket, decimal.NewFromInt(1), "SCALPING", "2026-10-22"); err != nil {
		t.Fatal(err)
	}
	_, hisState := b.api(t, http.MethodGet, "/my/state", nil)
	_, hisAccount := b.api(t, http.MethodGet, "/my/accounts/"+his, nil)
	_, hisBot := b.api(t, http.MethodPut, "/my/accounts/"+his+"/bot", bot)
	if hisAccount["bot"] == nil || hisAccount["balance"] == nil || hisBot["bot"] == nil {
		t.Fatalf("account %v, bot %v", hisAccount, hisBot)
	}
	for name, answer := range map[string]map[string]any{"close": closed, "state": hisState, "account": hisAccount, "bot": hisBot} {
		if raw, _ := json.Marshal(answer); strings.Contains(string(raw), "rebate") || strings.Contains(string(raw), "clawback") {
			t.Errorf("%s shows a customer the rebate: %s", name, raw)
		}
	}
	_, st := a.api(t, http.MethodGet, "/my/state", nil)
	raw, _ := json.Marshal(st)
	for _, leak := range []string{his, ticket, "b@example.com", "Binh", "lan@example.com", "sessions"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("a's state shows %s", leak)
		}
	}
	if _, st := b.api(t, http.MethodGet, "/my/state", nil); len(st["trades"].([]any)) != 1 {
		t.Fatalf("b's trades %v", st["trades"])
	}

	bot["interval_sec"] = 2
	if status, _ := a.api(t, http.MethodPut, "/my/accounts/"+mine+"/bot", bot); status != http.StatusBadRequest {
		t.Errorf("a bot faster than allowed: %d", status)
	}
	bot["interval_sec"] = 10
	if status, _ := a.api(t, http.MethodPut, "/my/accounts/"+mine+"/bot", bot); status != http.StatusOK || h.state.Bot(mine).DropRate != 0 {
		t.Errorf("own bot: %d, drops %d%%", status, h.state.Bot(mine).DropRate)
	}
	for i := 1; i <= memberMaxAccounts; i++ {
		status, out := a.api(t, http.MethodPost, "/my/accounts", map[string]string{"platform": "MT5", "currency": "USD"})
		if want := map[bool]int{true: http.StatusOK, false: http.StatusBadRequest}[i < memberMaxAccounts]; status != want {
			t.Fatalf("account %d: %d %v", i+1, status, out)
		}
	}
	_, st = a.api(t, http.MethodGet, "/my/state", nil)
	for n, balance := range st["balances"].(map[string]any) {
		if balance != "10000000" {
			t.Errorf("account %s starts with %v", n, balance)
		}
	}
	// A session opens nothing of the operator.
	h.broker.openControls, h.broker.adminToken = false, strings.Repeat("k", minAdminToken)
	if status, _ := a.api(t, http.MethodGet, "/sim/state", nil); status == http.StatusOK {
		t.Error("a customer reached /sim/state")
	}
}

func TestSessionEnds(t *testing.T) {
	h := newEmailHarness(t)
	v := h.visitor()
	v.signUp(t, "a@example.com", "An An")
	again, err := LoadState(h.state.path)
	if err != nil || len(again.Sessions) != 1 {
		t.Fatalf("a restart keeps sessions: %v", err)
	}
	if status, _ := v.api(t, http.MethodPost, "/logout", nil); status != http.StatusNoContent || len(h.state.Sessions) != 0 {
		t.Fatalf("logout: %d", status)
	}
	if status, _ := v.api(t, http.MethodGet, "/my/state", nil); status != http.StatusUnauthorized {
		t.Fatalf("after logout: %d", status)
	}
	h.clock = h.clock.Add(2 * time.Minute)
	if _, status, _, loc := v.codeStep(t, "/login", nil, "a@example.com"); status != http.StatusSeeOther || loc != "/" {
		t.Fatalf("signing in again asks for no name: %d %s", status, loc)
	}
	h.clock = h.clock.Add(sessionTTL + time.Second)
	if status, _ := v.api(t, http.MethodGet, "/my/state", nil); status != http.StatusUnauthorized {
		t.Fatalf("expired session: %d", status)
	}
}

func TestOtherSitesCannotAct(t *testing.T) {
	h := newEmailHarness(t)
	v := h.visitor()
	number := v.signUp(t, "a@example.com", "An An")
	for path, body := range map[string]string{
		"/my/positions": `{"account_number":"` + number + `","symbol":"XAUUSD","side":"BUY","lots":"1.00"}`,
		"/authorize":    with(oidcFields(), "continue", "1").Encode(), "/login": "email=x%40example.com", "/logout": "",
	} {
		req, _ := http.NewRequest(http.MethodPost, h.sim.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		resp, err := v.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
	h.idp.issuer = "https://broker.example"
	if c := h.idp.cookie("x", 1); !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || !strings.HasPrefix(c.Name, "__Host-") {
		t.Fatalf("cookie %+v", c)
	}
}

func TestStrangersCannotUseUpTheCodesOfCustomers(t *testing.T) {
	h := newEmailHarness(t)
	ask := func(email, ip string) int {
		req, _ := http.NewRequest(http.MethodPost, h.sim.URL+"/login", strings.NewReader(url.Values{"email": {email}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("CF-Connecting-IP", ip)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	h.idp.sendCode = func(context.Context, loginMail) error { return nil }
	for i := range loginPerVisitor {
		if s := ask(string(rune('a'+i))+"1@example.com", "203.0.113.1"); s != http.StatusOK {
			t.Fatalf("request %d: %d", i, s)
		}
	}
	if s := ask("z1@example.com", "203.0.113.1"); s != http.StatusTooManyRequests {
		t.Fatalf("one address over its limit: %d", s)
	}
	for i := range signupTotal - loginPerVisitor {
		ask(string(rune('a'+i))+"2@example.com", "203.0.113.2")
	}
	if s := ask("z3@example.com", "203.0.113.3"); s != http.StatusTooManyRequests {
		t.Fatalf("sign-ups over the total: %d", s)
	}
	if s := ask("lan@example.com", "203.0.113.4"); s != http.StatusOK {
		t.Fatalf("a customer must still get his code: %d", s)
	}
}

func TestStatementListsNewCustomers(t *testing.T) {
	h := newEmailHarness(t)
	number := h.visitor().signUp(t, "a@example.com", "An An")
	st, _ := h.statement(t, time.Now().UTC().Format(time.DateOnly), "tok")
	c, _ := h.state.ClientByEmail("a@example.com")
	found := func(cs []brokerv1.ClientUpsert) bool {
		for _, x := range cs {
			if x.ClientID == c.ClientID {
				return true
			}
		}
		return false
	}
	raw, _ := json.Marshal(st.Accounts)
	if !found(st.Clients) || !strings.Contains(string(raw), number) {
		t.Fatal("the statement misses a new customer")
	}
}

// The proxy in front of the broker replaces the Host header, and an old browser sends only its Origin.
func TestOldBrowserBehindTheProxy(t *testing.T) {
	idp := newEmailHarness(t).idp
	idp.issuer = "https://broker.example"
	guarded := idp.sameSite(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for origin, want := range map[string]int{"https://broker.example": http.StatusNoContent, "https://evil.example": http.StatusForbidden} {
		req := httptest.NewRequest(http.MethodPost, "https://origin.internal/login", nil)
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		guarded.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", origin, rec.Code, want)
		}
	}
}
