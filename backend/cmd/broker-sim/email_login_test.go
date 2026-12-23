package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var loginIDPattern = regexp.MustCompile(`name="login_id" value="([^"]+)"`)

type emailHarness struct {
	*harness
	sent  chan loginMail
	clock time.Time
}

func newEmailHarness(t *testing.T) *emailHarness {
	t.Helper()
	h := &emailHarness{harness: newHarness(t), sent: make(chan loginMail, 50), clock: time.Now()}
	h.post(t, "/sim/seed", nil)
	h.idp.insecurePicker = false
	h.idp.now = func() time.Time { return h.clock }
	h.idp.sendCode = func(_ context.Context, m loginMail) error {
		h.sent <- m
		return nil
	}
	return h
}

func (h *emailHarness) submit(t *testing.T, extra url.Values) (int, string, string) {
	t.Helper()
	form := url.Values{
		"oidc_client_id": {"zentrix-local"}, "redirect_uri": {testRedirect}, "response_type": {"code"},
		"state": {"s"}, "code_challenge": {"c"}, "code_challenge_method": {"S256"},
	}
	for k, v := range extra {
		form[k] = v
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.PostForm(h.sim.URL+"/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header.Get("Location")
}

func (h *emailHarness) request(t *testing.T, email string) string {
	t.Helper()
	status, body, _ := h.submit(t, url.Values{"email": {email}})
	m := loginIDPattern.FindStringSubmatch(body)
	if status != http.StatusOK || m == nil {
		t.Fatalf("request code for %s: %d", email, status)
	}
	return m[1]
}

func (h *emailHarness) code(t *testing.T) loginMail {
	t.Helper()
	select {
	case s := <-h.sent:
		return s
	case <-time.After(2 * time.Second):
		t.Fatal("no code was sent")
		return loginMail{}
	}
}

func wrongCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestEmailCodeSignsIn(t *testing.T) {
	h := newEmailHarness(t)
	id := h.request(t, " LQDat57@gmail.com ")
	sent := h.code(t)
	if sent.to != "lqdat57@gmail.com" || len(sent.code) != 6 {
		t.Fatalf("sent %+v", sent)
	}
	if status, _, loc := h.submit(t, url.Values{"login_id": {id}, "code": {wrongCode(sent.code)}}); status != http.StatusUnauthorized || loc != "" {
		t.Fatalf("wrong code: %d %s", status, loc)
	}
	status, _, loc := h.submit(t, url.Values{"login_id": {id}, "code": {sent.code}})
	back, _ := url.Parse(loc)
	if status != http.StatusFound || !strings.HasPrefix(loc, testRedirect) {
		t.Fatalf("right code: %d %s", status, loc)
	}
	if ac := h.idp.codes[back.Query().Get("code")]; ac == nil || ac.sub != "sim-lan" {
		t.Fatalf("signed in as %+v", ac)
	}
	if status, _, _ := h.submit(t, url.Values{"login_id": {id}, "code": {sent.code}}); status != http.StatusUnauthorized {
		t.Fatalf("code replay: %d", status)
	}
}

func TestEmailLoginHasNoShortcut(t *testing.T) {
	h := newEmailHarness(t)
	for name, form := range map[string]url.Values{
		"picker button": {"client_id": {"sim-minh"}}, "login_hint": {"login_hint": {"sim-minh"}},
		"made-up login": {"login_id": {"x"}, "code": {"123456"}},
	} {
		if status, _, loc := h.submit(t, form); status == http.StatusFound || loc != "" {
			t.Errorf("%s signed in: %d %s", name, status, loc)
		}
	}
	q := "client_id=zentrix-local&redirect_uri=" + url.QueryEscape(testRedirect) + "&response_type=code&code_challenge=c&code_challenge_method=S256&login_hint=sim-minh"
	resp, err := http.Get(h.sim.URL + "/authorize?" + q)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "sim-minh") || !strings.Contains(string(body), `name="email"`) {
		t.Fatalf("GET with login_hint: %d", resp.StatusCode)
	}
	h.idp.sendCode = nil
	if status, _, _ := h.submit(t, url.Values{"email": {"lqdat57@gmail.com"}}); status != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured mail must fail closed: %d", status)
	}
}

func TestEmailCodeLimits(t *testing.T) {
	h := newEmailHarness(t)
	id := h.request(t, "lqdat57@gmail.com")
	sent := h.code(t)
	if status, _, _ := h.submit(t, url.Values{"email": {"lqdat57@gmail.com"}}); status != http.StatusTooManyRequests {
		t.Fatalf("second code at once: %d", status)
	}
	for range loginCodeAttempts {
		h.submit(t, url.Values{"login_id": {id}, "code": {wrongCode(sent.code)}})
	}
	if status, _, _ := h.submit(t, url.Values{"login_id": {id}, "code": {sent.code}}); status != http.StatusUnauthorized {
		t.Fatalf("code still works after %d wrong tries: %d", loginCodeAttempts, status)
	}

	h.clock = h.clock.Add(2 * time.Minute)
	id = h.request(t, "lqdat57@gmail.com")
	sent = h.code(t)
	h.clock = h.clock.Add(loginCodeTTL + time.Second)
	if status, _, _ := h.submit(t, url.Values{"login_id": {id}, "code": {sent.code}}); status != http.StatusUnauthorized {
		t.Fatalf("expired code: %d", status)
	}
	for range loginPerEmail - 2 {
		h.request(t, "lqdat57@gmail.com")
		h.clock = h.clock.Add(2 * time.Minute)
	}
	if status, _, _ := h.submit(t, url.Values{"email": {"lqdat57@gmail.com"}}); status != http.StatusTooManyRequests {
		t.Fatalf("hourly limit: %d", status)
	}
}

func TestUnknownEmailLooksTheSame(t *testing.T) {
	h := newEmailHarness(t)
	_, known, _ := h.submit(t, url.Values{"email": {"lqdat57@gmail.com"}})
	h.code(t)
	_, unknown, _ := h.submit(t, url.Values{"email": {"nobody@gmail.com"}})
	clean := func(s, email string) string {
		return strings.ReplaceAll(loginIDPattern.ReplaceAllString(s, ""), email, "")
	}
	if clean(known, "lqdat57@gmail.com") != clean(unknown, "nobody@gmail.com") {
		t.Fatal("the page tells which emails have an account")
	}
	select {
	case s := <-h.sent:
		t.Fatalf("mail sent to a stranger: %+v", s)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestOpenAPICannotStealOrLeakAnEmail(t *testing.T) {
	h := newEmailHarness(t)
	steal := func(body string) int {
		resp, err := http.Post(h.sim.URL+"/sim/clients", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(raw), "vanthang23032001@gmail.com") {
			t.Fatalf("full email in response: %s", raw)
		}
		return resp.StatusCode
	}
	if s := steal(`{"client_id":"sim-minh","email":"thief@evil.example"}`); s != http.StatusBadRequest {
		t.Fatalf("email moved: %d", s)
	}
	if s := steal(`{"client_id":"a","email":"vanthang23032001@gmail.com"}`); s != http.StatusBadRequest {
		t.Fatalf("email shared: %d", s)
	}
	// The UI sends the masked email back when it edits a client.
	if s := steal(`{"client_id":"sim-minh","email":"v***1@gmail.com","name":"vanthang23032001"}`); s != http.StatusOK {
		t.Fatalf("edit with masked email: %d", s)
	}
	if c, _ := h.state.Client("sim-minh"); c.Email != "vanthang23032001@gmail.com" {
		t.Fatalf("email is now %s", c.Email)
	}
	resp, err := http.Get(h.sim.URL + "/sim/state")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(raw), "vanthang23032001@") || !strings.Contains(string(raw), "v***1@gmail.com") {
		t.Fatal("/sim/state must mask emails")
	}
}

func TestResendRequest(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			From, Subject, Text, HTML string
			To                        []string
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		if r.Header.Get("Authorization") != "Bearer key" || m.From != "Zentrix <a@b.c>" || len(m.To) != 1 || m.To[0] != "x@y.z" || !strings.Contains(m.Text, "123456") || !strings.Contains(m.HTML, "123456") || strings.Contains(m.Text+m.HTML, "{{") {
			t.Errorf("request %+v", m)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	send := resendSender(srv.Client(), srv.URL, "key", "Zentrix <a@b.c>", nil)
	if err := send(context.Background(), loginMail{to: "x@y.z", code: "123456"}); err != nil {
		t.Fatal(err)
	}
	status = http.StatusForbidden
	if err := send(context.Background(), loginMail{to: "x@y.z", code: "123456"}); err == nil {
		t.Fatal("a refused email must be an error")
	}
}

func TestLoginEmailContent(t *testing.T) {
	at := time.Date(2026, 12, 23, 16, 55, 0, 0, time.UTC)
	m := renderLoginEmail(loginMail{to: "a&b@c.vn", code: "012345", device: "Chrome trên macOS", ip: "203.0.113.7", requested: at}, nil)
	htmlBody, textBody := m.html, m.text
	for name, body := range map[string]string{"html": htmlBody, "text": textBody} {
		for _, want := range []string{"012345", "23:55, 23/12/2026", "00:05, 24/12/2026", "Chrome trên macOS", "203.0.113.7"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s misses %q", name, want)
			}
		}
		if strings.Contains(body, "{{") {
			t.Errorf("%s has an unfilled field", name)
		}
	}
	if !strings.Contains(htmlBody, "a&amp;b<wbr>@c.vn") || strings.Contains(htmlBody, "a&b") {
		t.Error("the address must be escaped in HTML")
	}
}

func TestVisitorDetails(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36":                   "Chrome trên macOS",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0":           "Edge trên Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 19_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.1 Mobile/15E148 Safari/604.1": "Safari trên iPhone",
		"Mozilla/5.0 (Linux; Android 16; SM-S938B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36":                  "Chrome trên Android",
		"<b>Gọi 0900 để nhận thưởng</b>": unknownVisitor, "": unknownVisitor,
	} {
		if got := deviceName(ua); got != want {
			t.Errorf("%q: %s, want %s", ua, got, want)
		}
	}
	for header, want := range map[string]string{
		"203.0.113.7": "203.0.113.7", "2001:db8::1": "2001:db8::1", "": "127.0.0.1", "<b>x</b>": "127.0.0.1", "fe80::1%<b>": "127.0.0.1",
	} {
		r := httptest.NewRequest(http.MethodPost, "/authorize", nil)
		r.RemoteAddr = "127.0.0.1:5000"
		r.Header.Set("CF-Connecting-IP", header)
		if got := visitorIP(r); got != want {
			t.Errorf("header %q: %s, want %s", header, got, want)
		}
	}
}

func TestCodeMailSaysWhoAsked(t *testing.T) {
	h := newEmailHarness(t)
	h.post(t, "/sim/clients", map[string]any{"client_id": "c9", "email": "trader@example.com"})
	form := url.Values{
		"oidc_client_id": {"zentrix-local"}, "redirect_uri": {testRedirect}, "response_type": {"code"},
		"code_challenge": {"c"}, "code_challenge_method": {"S256"}, "email": {"trader@example.com"},
	}
	req, _ := http.NewRequest(http.MethodPost, h.sim.URL+"/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0) Chrome/143.0.0.0 Safari/537.36")
	req.Header.Set("CF-Connecting-IP", "203.0.113.7")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if m := h.code(t); m.device != "Chrome trên Windows" || m.ip != "203.0.113.7" || !m.requested.Equal(h.clock) {
		t.Fatalf("mail %+v", m)
	}
}

// emailAdminStub plays zentrix-backend-go and Resend, which refuses the sender in badFrom.
func emailAdminStub(t *testing.T, choice, badFrom string) (send codeSender, mails *[]map[string]any, logs *[]map[string]string) {
	t.Helper()
	mails, logs = &[]map[string]any{}, &[]map[string]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/notifications/service/templates/LOGIN_CODE", func(w http.ResponseWriter, r *http.Request) {
		if choice == "" || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":` + choice + `}`))
	})
	mux.HandleFunc("POST /api/v1/notifications/service/logs", func(_ http.ResponseWriter, r *http.Request) {
		var l map[string]string
		_ = json.NewDecoder(r.Body).Decode(&l)
		*logs = append(*logs, l)
	})
	mux.HandleFunc("POST /emails", func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		if badFrom != "" && strings.Contains(m["from"].(string), badFrom) {
			http.Error(w, "domain is not verified", http.StatusForbidden)
			return
		}
		*mails = append(*mails, m)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	admin, err := newEmailAdmin(srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	return resendSender(srv.Client(), srv.URL+"/emails", "key", "Zentrix <env@z.test>", admin), mails, logs
}

func TestLoginEmailFollowsAdmin(t *testing.T) {
	m := loginMail{to: "a@b.vn", code: "735291", device: "Chrome trên macOS", ip: "203.0.113.7", requested: time.Now()}
	const custom = `{"content":{"subject":"Code {{code}}","title":"<b>Hi</b>","body":"Từ {{ ip }}\\nDòng 2","note":""},"from_name":"Zentrix VN","from_email":"new@z.test"}`

	send, mails, logs := emailAdminStub(t, custom, "")
	if err := send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	got := (*mails)[0]
	body := got["html"].(string)
	if got["subject"] != "Code 735291" || got["from"] != `"Zentrix VN" <new@z.test>` ||
		!strings.Contains(body, "&lt;b&gt;Hi&lt;/b&gt;") || !strings.Contains(body, "Từ 203.0.113.7") || !strings.Contains(body, ">735291<") {
		t.Fatalf("mail %v", got)
	}
	l := (*logs)[0]
	if l["status"] != statusSent || l["from_email"] != "new@z.test" || l["subject"] != "Code "+maskedCode {
		t.Fatalf("log %v", l)
	}

	send, mails, logs = emailAdminStub(t, custom, "new@z.test")
	if err := send(context.Background(), m); err != nil || (*mails)[0]["from"] != "Zentrix <env@z.test>" {
		t.Fatalf("a refused sender must fall back: %v %v", err, *mails)
	}
	if l := (*logs)[0]; l["status"] != statusSent || l["from_email"] != "env@z.test" || !strings.Contains(l["error"], "not verified") {
		t.Fatalf("log %v", l)
	}

	send, mails, logs = emailAdminStub(t, "", "")
	if err := send(context.Background(), m); err != nil || (*mails)[0]["subject"] != "Mã đăng nhập Zentrix: 735291" {
		t.Fatalf("without the backend the built-in email is used: %v %v", err, *mails)
	}

	send, _, logs = emailAdminStub(t, `{}`, "env@z.test")
	if err := send(context.Background(), m); err == nil || (*logs)[0]["status"] != statusFailed {
		t.Fatalf("a failed send must be reported: %v %v", err, *logs)
	}
	if raw, _ := json.Marshal(*logs); strings.Contains(string(raw), "735291") {
		t.Fatal("the code reached the history")
	}
}

func TestEmailAdminConfig(t *testing.T) {
	for _, c := range []struct {
		base, token string
		ok          bool
	}{{"", "", true}, {"https://api.z.test", "t", true}, {"http://127.0.0.1:8080", "t", true}, {"http://api.z.test", "t", false}, {"https://api.z.test", "", false}, {"", "t", false}} {
		if _, err := newEmailAdmin(c.base, c.token); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
