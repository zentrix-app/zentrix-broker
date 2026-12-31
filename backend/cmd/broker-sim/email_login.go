package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
)

const (
	loginCodeTTL      = 10 * time.Minute
	loginCodeAttempts = 5
	loginResendWait   = time.Minute
	loginEmailWindow  = time.Hour
	loginPerEmail     = 5  // codes per email per window
	loginPerVisitor   = 20 // codes per address per window
	// Codes for everyone per window, which protects the mail quota. Counted apart, so strangers cannot use up the codes of
	// customers.
	loginTotal  = 40
	signupTotal = 40
	resendURL   = "https://api.resend.com/emails"
)

// codeSender delivers a sign-in code to an inbox.
type codeSender func(ctx context.Context, m loginMail) error

// loginMail is a sign-in code and who asked for it.
type loginMail struct {
	to, code, device, ip string
	requested            time.Time
}

// pendingLogin is a sign-in waiting for its emailed code. Once verified it waits for the name of a new customer.
type pendingLogin struct {
	email    string
	codeHash [32]byte
	attempts int
	verified bool
	expires  time.Time
}

// resendError is a refusal by the Resend API.
type resendError struct {
	status int
	detail string
}

func (e *resendError) Error() string {
	return fmt.Sprintf("resend returned %d: %s", e.status, e.detail)
}

// refused reports that Resend did not accept the email because of its content or sender.
func refused(err error) bool {
	var e *resendError
	return errors.As(err, &e) && (e.status == http.StatusBadRequest || e.status == http.StatusForbidden || e.status == http.StatusUnprocessableEntity)
}

// resendSender sends codes through the Resend HTTP API with the text and sender admins chose, if any.
func resendSender(client *http.Client, endpoint, apiKey, from string, admin *emailAdmin) codeSender {
	return func(ctx context.Context, m loginMail) error {
		choice := admin.choice(ctx)
		mail := renderLoginEmail(m, choice.Content)
		used, note := choice.senderFrom(from), ""
		err := postResend(ctx, client, endpoint, apiKey, used, m.to, mail)
		if used != from && refused(err) {
			// A sender that Resend refuses must not lock everyone out.
			note = "Địa chỉ gửi đã cài bị từ chối, đã dùng địa chỉ mặc định: " + err.Error()
			used = from
			err = postResend(ctx, client, endpoint, apiKey, used, m.to, mail)
		}
		admin.report(ctx, m, mail.logSubject, used, note, err)
		return err
	}
}

func postResend(ctx context.Context, client *http.Client, endpoint, apiKey, from, to string, m renderedMail) error {
	body, err := json.Marshal(map[string]any{"from": from, "to": []string{to}, "subject": m.subject, "text": m.text, "html": m.html})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return &resendError{status: resp.StatusCode, detail: string(msg)}
	}
	return nil
}

// allowCode applies the limits to every email, known or not. Needs mu.
func (p *IdP) allowCode(email, ip string, now time.Time) bool {
	_, known := p.state.ClientByEmail(email)
	total, limit := 0, signupTotal
	if known {
		limit = loginTotal
	}
	for k, times := range p.sent {
		kept := times[:0]
		for _, t := range times {
			if now.Sub(t) < loginEmailWindow {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(p.sent, k)
			continue
		}
		p.sent[k] = kept
		if strings.HasPrefix(k, visitorKey) {
			continue
		}
		if _, same := p.state.ClientByEmail(k); same == known {
			total += len(kept)
		}
	}
	mine, visitor := p.sent[email], p.sent[visitorKey+ip]
	if len(mine) >= loginPerEmail || (len(mine) > 0 && now.Sub(mine[len(mine)-1]) < loginResendWait) || len(visitor) >= loginPerVisitor || total >= limit {
		return false
	}
	p.sent[email], p.sent[visitorKey+ip] = append(mine, now), append(visitor, now)
	return true
}

// visitorKey marks the entries of IdP.sent that count an address; no email starts like this.
const visitorKey = "ip "

// startEmailLogin emails a code and returns the pending login id, or "" when the limits refuse it.
func (p *IdP) startEmailLogin(email, device, ip string) string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return ""
	}
	code := fmt.Sprintf("%06d", n)
	now, id := p.now(), randomID(24)

	p.mu.Lock()
	for k, l := range p.logins {
		if now.After(l.expires) {
			delete(p.logins, k)
		}
	}
	if !p.allowCode(email, ip, now) {
		p.mu.Unlock()
		return ""
	}
	p.logins[id] = &pendingLogin{email: email, codeHash: sha256.Sum256([]byte(id + code)), expires: now.Add(loginCodeTTL)}
	p.mu.Unlock()

	// Sent in the background: the page does not wait for the mail service.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := p.sendCode(ctx, loginMail{to: email, code: code, device: device, ip: ip, requested: now}); err != nil {
			log.Printf("sign-in code for %s not sent: %v", maskEmail(email), err)
		}
	}()
	return id
}

// checkCode returns the email once its code is right; a login ends after too many wrong codes.
func (p *IdP) checkCode(id, code string) (email string, verified, alive bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.logins[id]
	if l == nil || p.now().After(l.expires) {
		delete(p.logins, id)
		return "", false, false
	}
	if l.verified {
		return l.email, false, false // a code works once
	}
	l.attempts++
	sum := sha256.Sum256([]byte(id + strings.TrimSpace(code)))
	if subtle.ConstantTimeCompare(sum[:], l.codeHash[:]) == 1 {
		l.verified = true
		return l.email, true, true
	}
	if l.attempts >= loginCodeAttempts {
		delete(p.logins, id)
		return l.email, false, false
	}
	return l.email, false, true
}

// verifiedEmail is the email of a login whose code was right; take ends the login.
func (p *IdP) verifiedEmail(id string, take bool) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.logins[id]
	if l == nil || !l.verified || p.now().After(l.expires) {
		return ""
	}
	if take {
		delete(p.logins, id)
	}
	return l.email
}

type signInPage struct {
	Action     string // where the forms are sent
	Hidden     map[string]string
	ForZentrix bool // the customer comes from Zentrix and goes back there
	ForOps     bool // an operator goes on to his console
	Session    *Client
	LoginID    string
	NeedsName  bool
	Email      string
	Name       string
	Error      string
}

// signIn runs the steps email, code and, for a new email, name. It returns the client once he is signed in, with the
// session cookie set, and has answered the request otherwise.
func (p *IdP) signIn(w http.ResponseWriter, r *http.Request, page signInPage) (string, bool) {
	form := url.Values{}
	if r.Method == http.MethodPost {
		form = r.PostForm
	}
	if c, ok := p.signedIn(r); ok && !form.Has("email") && !form.Has("login_id") && !form.Has("other") {
		status := http.StatusOK
		if form.Has("continue") {
			if form.Get("continue") == c.ClientID {
				return c.ClientID, true
			}
			// Another tab signed somebody else in after this page was shown.
			status, page.Error = http.StatusConflict, "Trình duyệt này đã chuyển sang tài khoản khác. Hãy kiểm tra lại trước khi tiếp tục."
		}
		page.Session = &c
		renderSignIn(w, status, page)
		return "", false
	}
	if p.sendCode == nil {
		page.Error = "Đăng nhập bằng email chưa được cấu hình."
		renderSignIn(w, http.StatusServiceUnavailable, page)
		return "", false
	}

	id := form.Get("login_id")
	switch {
	case id != "" && form.Has("name"):
		return p.finishSignUp(w, page, id, form.Get("name"))
	case id != "":
		email, verified, alive := p.checkCode(id, form.Get("code"))
		page.Email = email
		if verified {
			if c, known := p.state.ClientByEmail(email); known {
				p.verifiedEmail(id, true)
				return p.enter(w, c.ClientID)
			}
			page.LoginID, page.NeedsName = id, true
			renderSignIn(w, http.StatusOK, page)
			return "", false
		}
		page.Error = "Mã đã hết hạn hoặc nhập sai quá nhiều lần. Hãy lấy mã mới."
		if alive {
			page.LoginID, page.Error = id, "Mã không đúng, hãy thử lại."
		}
		renderSignIn(w, http.StatusUnauthorized, page)
	case form.Has("email"):
		page.Email = strings.ToLower(strings.TrimSpace(form.Get("email")))
		if addr, err := mail.ParseAddress(page.Email); err != nil || addr.Address != page.Email || len(page.Email) > 254 {
			page.Error = "Email không hợp lệ."
			renderSignIn(w, http.StatusBadRequest, page)
			return "", false
		}
		if page.LoginID = p.startEmailLogin(page.Email, deviceName(r.UserAgent()), visitorIP(r)); page.LoginID == "" {
			page.Error = "Bạn vừa yêu cầu mã. Hãy đợi một lúc rồi thử lại."
			renderSignIn(w, http.StatusTooManyRequests, page)
			return "", false
		}
		renderSignIn(w, http.StatusOK, page)
	default:
		renderSignIn(w, http.StatusOK, page)
	}
	return "", false
}

// finishSignUp opens the account of a verified new email.
func (p *IdP) finishSignUp(w http.ResponseWriter, page signInPage, id, rawName string) (string, bool) {
	page.Email, page.Name = p.verifiedEmail(id, false), rawName
	if page.Email == "" {
		page.Error = "Phiên đăng ký đã hết hạn. Hãy lấy mã mới."
		renderSignIn(w, http.StatusUnauthorized, page)
		return "", false
	}
	name, err := cleanName(rawName)
	if err != nil {
		page.LoginID, page.NeedsName, page.Error = id, true, err.Error()
		renderSignIn(w, http.StatusBadRequest, page)
		return "", false
	}
	email := p.verifiedEmail(id, true)
	if email == "" { // the same form sent twice at once
		page.Error = "Phiên đăng ký đã hết hạn. Hãy lấy mã mới."
		renderSignIn(w, http.StatusUnauthorized, page)
		return "", false
	}
	c, acc, isNew, err := p.state.Register(email, name, p.now())
	if err != nil {
		log.Printf("sign-up of %s failed: %v", maskEmail(email), err)
		page.Error = "Chưa mở được tài khoản. Hãy thử lại sau."
		renderSignIn(w, http.StatusInternalServerError, page)
		return "", false
	}
	if isNew && p.onRegistered != nil {
		go p.onRegistered(c, acc)
	}
	return p.enter(w, c.ClientID)
}

func (p *IdP) enter(w http.ResponseWriter, clientID string) (string, bool) {
	if err := p.startSession(w, clientID); err != nil {
		http.Error(w, "try again", http.StatusInternalServerError)
		return "", false
	}
	return clientID, true
}

// login signs somebody in to the broker's own site; ?to=ops brings an operator to his console.
func (p *IdP) login(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	page, target := signInPage{Action: "/login"}, "/"
	if r.URL.Query().Get("to") == "ops" {
		page.Action, page.ForOps, target = "/login?to=ops", true, "/ops"
	}
	if _, done := p.signIn(w, r, page); done {
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}

func renderSignIn(w http.ResponseWriter, status int, page signInPage) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_ = signInTemplate.Execute(w, page)
}

var signInTemplate = template.Must(template.New("sign-in").Parse(`<!doctype html>
<html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="icon" type="image/svg+xml" href="/favicon.svg"><title>Zentrix Broker</title>
<style>*{box-sizing:border-box}body{font-family:system-ui,sans-serif;margin:0;min-height:100vh;display:grid;place-items:center;padding:16px;background:#0a1117;color:#eef5f8}
main{width:100%;max-width:400px}h1{font-size:24px;margin:0 0 8px}p{color:#c3d1da;line-height:1.5;margin:0 0 20px;overflow-wrap:anywhere}
label{display:block;font-size:14px;margin-bottom:6px}input{width:100%;height:48px;padding:0 14px;font-size:16px;border-radius:12px;border:1px solid #2a3e4b;background:#101a22;color:inherit}
input:focus-visible,button:focus-visible{outline:2px solid #00ff7f;outline-offset:2px}.code{font-size:24px;letter-spacing:8px;text-align:center}
button{width:100%;height:48px;margin-top:16px;border:0;border-radius:12px;background:#00ff7f;color:#0a1117;font-size:16px;font-weight:600;cursor:pointer}
.link{background:none;color:#c3d1da;font-weight:400;font-size:14px;text-decoration:underline;margin-top:8px}.who{padding:12px 14px;border:1px solid #2a3e4b;border-radius:12px;background:#101a22}.who b{display:block;color:#eef5f8}.err{color:#ffadbd;margin:0 0 16px}</style></head>
<body><main>{{define "hidden"}}{{range $k, $v := .Hidden}}<input type="hidden" name="{{$k}}" value="{{$v}}">{{end}}{{end}}{{define "error"}}{{with .Error}}<p class="err" role="alert">{{.}}</p>{{end}}{{end}}{{if .Session}}<h1>Tiếp tục với tài khoản này?</h1>
{{template "error" .}}
<p class="who"><b>{{.Session.Name}}</b>{{.Session.Email}}</p>
<form method="post" action="{{.Action}}">{{template "hidden" .}}<button name="continue" value="{{.Session.ClientID}}" autofocus>{{if .ForZentrix}}Đăng nhập Zentrix{{else if .ForOps}}Vào trang vận hành{{else}}Vào trang giao dịch{{end}}</button></form>
<form method="post" action="{{.Action}}">{{template "hidden" .}}<button class="link" name="other" value="1">Dùng tài khoản khác</button></form>
{{else if .NeedsName}}<h1>Mở tài khoản mới</h1><p>{{.Email}} chưa có tài khoản sàn. Điền tên để mở, bạn sẽ có ngay một tài khoản MT5 với 10,000,000 USD.</p>
{{template "error" .}}
<form method="post" action="{{.Action}}">{{template "hidden" .}}<input type="hidden" name="login_id" value="{{.LoginID}}">
<label for="name">Họ và tên</label><input id="name" name="name" autocomplete="name" minlength="2" maxlength="100" value="{{.Name}}" required autofocus>
<button>Mở tài khoản</button></form>
{{else if .LoginID}}<h1>Nhập mã</h1>
<p>Chúng tôi đã gửi mã 6 số tới {{.Email}}. Hãy xem cả mục Spam.</p>
{{template "error" .}}
<form method="post" action="{{.Action}}">{{template "hidden" .}}<input type="hidden" name="login_id" value="{{.LoginID}}">
<label for="code">Mã 6 số</label><input class="code" id="code" name="code" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}" maxlength="6" required autofocus>
<button>Tiếp tục</button></form>
<form method="post" action="{{.Action}}">{{template "hidden" .}}<button class="link" name="other" value="1">Dùng email khác hoặc lấy mã mới</button></form>
{{else}}<h1>Đăng nhập hoặc mở tài khoản</h1><p>Nhập email, chúng tôi sẽ gửi mã cho bạn. Email mới sẽ được mở tài khoản sàn.</p>
{{template "error" .}}
<form method="post" action="{{.Action}}">{{template "hidden" .}}
<label for="email">Email</label><input id="email" name="email" type="email" autocomplete="email" maxlength="254" value="{{.Email}}" required autofocus>
<button>Gửi mã</button></form>{{end}}</main></body></html>`))
