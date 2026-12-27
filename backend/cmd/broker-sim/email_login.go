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
	loginTotal        = 40 // codes for everyone per window: protects the mail quota
	resendURL         = "https://api.resend.com/emails"
)

// codeSender delivers a sign-in code to an inbox.
type codeSender func(ctx context.Context, m loginMail) error

// loginMail is a sign-in code and who asked for it.
type loginMail struct {
	to, code, device, ip string
	requested            time.Time
}

// pendingLogin is a sign-in waiting for its emailed code; sub is empty for an unknown email.
type pendingLogin struct {
	sub      string
	email    string
	codeHash [32]byte
	attempts int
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

// allowCode applies the limits to every email, known or not, so they reveal nothing. Needs mu.
func (p *IdP) allowCode(email string, now time.Time) bool {
	total := 0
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
		if _, known := p.state.ClientByEmail(k); known {
			total += len(kept)
		}
	}
	mine := p.sent[email]
	if len(mine) >= loginPerEmail || (len(mine) > 0 && now.Sub(mine[len(mine)-1]) < loginResendWait) || total >= loginTotal {
		return false
	}
	p.sent[email] = append(mine, now)
	return true
}

// startEmailLogin emails a code and returns the pending login id, or "" when the limits refuse it.
func (p *IdP) startEmailLogin(email, device, ip string) string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return ""
	}
	code := fmt.Sprintf("%06d", n)
	client, known := p.state.ClientByEmail(email)
	now, id := p.now(), randomID(24)

	p.mu.Lock()
	for k, l := range p.logins {
		if now.After(l.expires) {
			delete(p.logins, k)
		}
	}
	if !p.allowCode(email, now) {
		p.mu.Unlock()
		return ""
	}
	l := &pendingLogin{email: email, codeHash: sha256.Sum256([]byte(id + code)), expires: now.Add(loginCodeTTL)}
	if known {
		l.sub = client.ClientID
	}
	p.logins[id] = l
	p.mu.Unlock()

	if known {
		// Sent in the background: neither timing nor errors tell a stranger which emails exist.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := p.sendCode(ctx, loginMail{to: email, code: code, device: device, ip: ip, requested: now}); err != nil {
				log.Printf("sign-in code for %s not sent: %v", client.ClientID, err)
			}
		}()
	}
	return id
}

// finishEmailLogin returns the signed-in client; a login ends after success or too many wrong codes.
func (p *IdP) finishEmailLogin(id, code string) (sub, email string, alive bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.logins[id]
	if l == nil || p.now().After(l.expires) {
		delete(p.logins, id)
		return "", "", false
	}
	l.attempts++
	sum := sha256.Sum256([]byte(id + strings.TrimSpace(code)))
	if subtle.ConstantTimeCompare(sum[:], l.codeHash[:]) == 1 && l.sub != "" {
		delete(p.logins, id)
		return l.sub, l.email, false
	}
	if l.attempts >= loginCodeAttempts {
		delete(p.logins, id)
		return "", l.email, false
	}
	return "", l.email, true
}

type emailPage struct {
	Hidden  map[string]string
	LoginID string
	Email   string
	Error   string
}

// emailLogin runs the email and code steps; it returns the client once the code is right.
func (p *IdP) emailLogin(w http.ResponseWriter, r *http.Request, hidden map[string]string) (string, bool) {
	page := emailPage{Hidden: hidden}
	if p.sendCode == nil {
		page.Error = "Đăng nhập bằng email chưa được cấu hình."
		renderEmailPage(w, http.StatusServiceUnavailable, page)
		return "", false
	}
	form := url.Values{}
	if r.Method == http.MethodPost {
		form = r.PostForm
	}
	switch {
	case form.Get("login_id") != "":
		sub, email, alive := p.finishEmailLogin(form.Get("login_id"), form.Get("code"))
		if sub != "" {
			return sub, true
		}
		page.Email, page.Error = email, "Mã đã hết hạn hoặc nhập sai quá nhiều lần. Hãy lấy mã mới."
		if alive {
			page.LoginID, page.Error = form.Get("login_id"), "Mã không đúng, hãy thử lại."
		}
		renderEmailPage(w, http.StatusUnauthorized, page)
	case form.Has("email"):
		page.Email = strings.ToLower(strings.TrimSpace(form.Get("email")))
		if addr, err := mail.ParseAddress(page.Email); err != nil || addr.Address != page.Email || len(page.Email) > 254 {
			page.Error = "Email không hợp lệ."
			renderEmailPage(w, http.StatusBadRequest, page)
			return "", false
		}
		if page.LoginID = p.startEmailLogin(page.Email, deviceName(r.UserAgent()), visitorIP(r)); page.LoginID == "" {
			page.Error = "Bạn vừa yêu cầu mã. Hãy đợi một lúc rồi thử lại."
			renderEmailPage(w, http.StatusTooManyRequests, page)
			return "", false
		}
		renderEmailPage(w, http.StatusOK, page)
	default:
		renderEmailPage(w, http.StatusOK, page)
	}
	return "", false
}

func renderEmailPage(w http.ResponseWriter, status int, page emailPage) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_ = emailLoginPage.Execute(w, page)
}

var emailLoginPage = template.Must(template.New("email-login").Parse(`<!doctype html>
<html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="icon" type="image/svg+xml" href="/favicon.svg"><title>Đăng nhập</title>
<style>*{box-sizing:border-box}body{font-family:system-ui,sans-serif;margin:0;min-height:100vh;display:grid;place-items:center;padding:16px;background:#0a1117;color:#eef5f8}
main{width:100%;max-width:400px}h1{font-size:24px;margin:0 0 8px}p{color:#c3d1da;line-height:1.5;margin:0 0 20px;overflow-wrap:anywhere}
label{display:block;font-size:14px;margin-bottom:6px}input{width:100%;height:48px;padding:0 14px;font-size:16px;border-radius:12px;border:1px solid #2a3e4b;background:#101a22;color:inherit}
input:focus-visible,button:focus-visible{outline:2px solid #00ff7f;outline-offset:2px}.code{font-size:24px;letter-spacing:8px;text-align:center}
button{width:100%;height:48px;margin-top:16px;border:0;border-radius:12px;background:#00ff7f;color:#0a1117;font-size:16px;font-weight:600;cursor:pointer}
.link{background:none;color:#c3d1da;font-weight:400;font-size:14px;text-decoration:underline;margin-top:8px}.err{color:#ffadbd;margin:0 0 16px}</style></head>
<body><main>{{$hidden := .Hidden}}{{if .LoginID}}<h1>Nhập mã đăng nhập</h1>
<p>Nếu {{.Email}} đã có tài khoản, bạn sẽ nhận được mã 6 số trong ít phút. Hãy xem cả mục Spam.</p>
{{with .Error}}<p class="err" role="alert">{{.}}</p>{{end}}
<form method="post" action="/authorize">{{range $k, $v := $hidden}}<input type="hidden" name="{{$k}}" value="{{$v}}">{{end}}<input type="hidden" name="login_id" value="{{.LoginID}}">
<label for="code">Mã 6 số</label><input class="code" id="code" name="code" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}" maxlength="6" required autofocus>
<button>Đăng nhập</button></form>
<form method="post" action="/authorize">{{range $k, $v := $hidden}}<input type="hidden" name="{{$k}}" value="{{$v}}">{{end}}<button class="link">Dùng email khác hoặc lấy mã mới</button></form>
{{else}}<h1>Đăng nhập</h1><p>Nhập email tài khoản sàn, chúng tôi sẽ gửi mã đăng nhập cho bạn.</p>
{{with .Error}}<p class="err" role="alert">{{.}}</p>{{end}}
<form method="post" action="/authorize">{{range $k, $v := $hidden}}<input type="hidden" name="{{$k}}" value="{{$v}}">{{end}}
<label for="email">Email</label><input id="email" name="email" type="email" autocomplete="email" maxlength="254" value="{{.Email}}" required autofocus>
<button>Gửi mã</button></form>{{end}}</main></body></html>`))
