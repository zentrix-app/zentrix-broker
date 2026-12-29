package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

const sessionTTL = 7 * 24 * time.Hour

// Session is a signed-in browser. The state keeps the hash of its token only.
type Session struct {
	ClientID string    `json:"client_id"`
	Expires  time.Time `json:"expires"`
}

func sessionKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// StartSession returns the token of a new session and forgets the expired ones.
func (s *State) StartSession(clientID string, now time.Time) (string, error) {
	token := randomHex(32)
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, old := range s.Sessions {
		if now.After(old.Expires) {
			delete(s.Sessions, k)
		}
	}
	if s.Sessions == nil {
		s.Sessions = map[string]Session{}
	}
	s.Sessions[sessionKey(token)] = Session{ClientID: clientID, Expires: now.Add(sessionTTL).UTC()}
	return token, s.save()
}

func (s *State) EndSession(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.Sessions[sessionKey(token)]; !ok {
		return nil
	}
	delete(s.Sessions, sessionKey(token))
	return s.save()
}

// SessionClient is the customer signed in with the token.
func (s *State) SessionClient(token string, now time.Time) (Client, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.Sessions[sessionKey(token)]
	if !ok || now.After(session.Expires) {
		return Client{}, false
	}
	c, ok := s.Clients[session.ClientID]
	if !ok {
		return Client{}, false
	}
	return *c, true
}

// cookie carries the session token; the __Host- prefix ties it to this exact https host.
func (p *IdP) cookie(token string, maxAge int) *http.Cookie {
	c := &http.Cookie{Name: "zentrix_broker", Value: token, Path: "/", MaxAge: maxAge, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if strings.HasPrefix(p.issuer, "https://") {
		c.Name, c.Secure = "__Host-"+c.Name, true
	}
	return c
}

func (p *IdP) sessionToken(r *http.Request) string {
	if c, err := r.Cookie(p.cookie("", 0).Name); err == nil {
		return c.Value
	}
	return ""
}

func (p *IdP) signedIn(r *http.Request) (Client, bool) {
	token := p.sessionToken(r)
	if token == "" {
		return Client{}, false
	}
	return p.state.SessionClient(token, p.now())
}

func (p *IdP) startSession(w http.ResponseWriter, clientID string) error {
	token, err := p.state.StartSession(clientID, p.now())
	if err != nil {
		return err
	}
	http.SetCookie(w, p.cookie(token, int(sessionTTL.Seconds())))
	return nil
}

func (p *IdP) logout(w http.ResponseWriter, r *http.Request) {
	if err := p.state.EndSession(p.sessionToken(r)); err != nil {
		http.Error(w, "try again", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, p.cookie("", -1))
	w.WriteHeader(http.StatusNoContent)
}

type memberKey struct{}

// requireMember lets a signed-in customer through; memberOf then tells who it is.
func (p *IdP) requireMember(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		c, ok := p.signedIn(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in first", "code": "SIGNED_OUT"})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), memberKey{}, c)))
	})
}

func memberOf(r *http.Request) Client {
	c, _ := r.Context().Value(memberKey{}).(Client)
	return c
}
