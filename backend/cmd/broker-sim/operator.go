package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/mail"
	"strings"
)

const minAdminToken = 32

// checkAdminToken refuses a token short enough to guess.
func checkAdminToken(token string) error {
	if token != "" && len(token) < minAdminToken {
		return errors.New("SIM_ADMIN_TOKEN must be at least 32 characters")
	}
	return nil
}

// parseOperators reads SIM_OPERATOR_EMAILS, "a@b.c,d@e.f".
func parseOperators(raw string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		email := strings.ToLower(strings.TrimSpace(part))
		if email == "" {
			continue
		}
		if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
			return nil, errors.New("SIM_OPERATOR_EMAILS has an invalid address")
		}
		out[email] = true
	}
	return out, nil
}

// requireOperator lets two callers control the simulator: scripts with SIM_ADMIN_TOKEN, and people who signed in with an
// email of SIM_OPERATOR_EMAILS. When neither is set nobody can.
func (b *Broker) requireOperator(next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(b.adminToken))
	bySession := next
	if b.idp != nil {
		bySession = b.idp.sameSite(next) // a cookie also comes with requests other sites make
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if b.openControls {
			next.ServeHTTP(w, r)
			return
		}
		if b.adminToken == "" && len(b.operators) == 0 {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "simulator controls are off: set SIM_OPERATOR_EMAILS or SIM_ADMIN_TOKEN", "code": "SIM_CONTROLS_OFF"})
			return
		}
		if auth := r.Header.Get("Authorization"); auth == "" && b.idp != nil {
			if c, ok := b.idp.signedIn(r); ok {
				if b.operators[strings.ToLower(c.Email)] {
					bySession.ServeHTTP(w, r)
					return
				}
				writeJSON(w, http.StatusForbidden, map[string]string{"error": c.Email + " is not an operator", "code": "SIM_NOT_OPERATOR", "email": c.Email})
				return
			}
		} else if token, isBearer := strings.CutPrefix(auth, "Bearer "); isBearer && b.adminToken != "" {
			if got := sha256.Sum256([]byte(token)); subtle.ConstantTimeCompare(got[:], want[:]) == 1 {
				next.ServeHTTP(w, r)
				return
			}
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in as an operator", "code": "SIM_UNAUTHORIZED"})
	})
}
