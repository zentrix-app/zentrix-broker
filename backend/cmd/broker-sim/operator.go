package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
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

// requireOperator lets only the holder of SIM_ADMIN_TOKEN control the simulator; without a token nobody can.
func (b *Broker) requireOperator(next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(b.adminToken))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if b.openControls {
			next.ServeHTTP(w, r)
			return
		}
		if b.adminToken == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "simulator controls are off: set SIM_ADMIN_TOKEN", "code": "SIM_CONTROLS_OFF"})
			return
		}
		token, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		got := sha256.Sum256([]byte(token))
		if !isBearer || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "operator token required", "code": "SIM_UNAUTHORIZED"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
