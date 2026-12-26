package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
)

const (
	emailAdminTimeout  = 2 * time.Second
	emailAdminMaxReply = 64 << 10
	loginTemplateKey   = "LOGIN_CODE"
	maskedCode         = "••••••"
	statusSent         = "SENT"
	statusFailed       = "FAILED"
)

// emailContent is the text admins may edit; {{name}} placeholders are filled when sending.
type emailContent struct {
	Subject string `json:"subject"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	Note    string `json:"note"`
}

// emailChoice is what admins set for the login email; empty fields mean the built-in ones.
type emailChoice struct {
	Content   *emailContent `json:"content"`
	FromName  string        `json:"from_name"`
	FromEmail string        `json:"from_email"`
}

// emailAdmin talks to zentrix-backend-go, where admins manage emails; nil means it is not linked.
type emailAdmin struct {
	client      *http.Client
	base, token string
}

func newEmailAdmin(base, token string) (*emailAdmin, error) {
	if base == "" && token == "" {
		return nil, nil
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || token == "" {
		return nil, errors.New("EMAIL_ADMIN_URL and EMAIL_SERVICE_TOKEN must be set together")
	}
	if host := u.Hostname(); u.Scheme != "https" && host != "localhost" && host != "127.0.0.1" {
		return nil, errors.New("EMAIL_ADMIN_URL must use https outside this machine")
	}
	// A redirect would carry the token to another address.
	client := &http.Client{Timeout: emailAdminTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &emailAdmin{client: client, base: strings.TrimRight(base, "/") + "/api/v1/notifications/service", token: token}, nil
}

func (a *emailAdmin) call(ctx context.Context, method, path string, body, out any) error {
	var payload bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&payload).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, &payload)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("email admin returned %s", resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, emailAdminMaxReply)).Decode(out)
}

// choice never fails: when the backend is away, the built-in text and sender are used.
func (a *emailAdmin) choice(ctx context.Context) emailChoice {
	var reply struct {
		Data emailChoice `json:"data"`
	}
	if a == nil {
		return reply.Data
	}
	if err := a.call(ctx, http.MethodGet, "/templates/"+loginTemplateKey, nil, &reply); err != nil {
		log.Printf("login email text not read, using the built-in one: %v", err)
		return emailChoice{}
	}
	if c := reply.Data.Content; c != nil && (c.Subject == "" || c.Title == "" || c.Body == "") {
		reply.Data.Content = nil
	}
	return reply.Data
}

// report adds the attempt to the history admins see; the code itself is never sent.
func (a *emailAdmin) report(ctx context.Context, m loginMail, subject, from string, note string, sendErr error) {
	if a == nil {
		return
	}
	entry := map[string]string{"template": loginTemplateKey, "recipient": m.to, "subject": subject, "from_email": addressOf(from), "status": statusSent, "error": note}
	if sendErr != nil {
		entry["status"], entry["error"] = statusFailed, sendErr.Error()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailAdminTimeout)
	defer cancel()
	if err := a.call(ctx, http.MethodPost, "/logs", entry, nil); err != nil {
		log.Printf("login email not added to the history: %v", err)
	}
}

func addressOf(from string) string {
	if addr, err := mail.ParseAddress(from); err == nil {
		return addr.Address
	}
	return ""
}

// senderFrom applies the admin's name and address on top of RESEND_FROM.
func (c emailChoice) senderFrom(fallback string) string {
	if c.FromName == "" && c.FromEmail == "" {
		return fallback
	}
	addr, err := mail.ParseAddress(fallback)
	if err != nil {
		return fallback
	}
	if c.FromName != "" {
		addr.Name = c.FromName
	}
	if c.FromEmail != "" {
		addr.Address = c.FromEmail
	}
	return fmt.Sprintf("%q <%s>", addr.Name, addr.Address)
}
