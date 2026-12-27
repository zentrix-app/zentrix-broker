package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"html/template"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// IdP is a minimal OpenID Connect provider standing in for the broker SSO:
// Authorization Code + PKCE (S256), RS256 id_tokens, discovery and JWKS.
// auth-svc talks to it exactly as it would to the real broker.
type IdP struct {
	issuer       string
	clientID     string
	clientSecret string // empty: public client (PKCE only)
	redirects    map[string]bool
	state        *State
	key          *rsa.PrivateKey
	keyID        string
	now          func() time.Time

	sendCode       codeSender // nil: email sign-in is not configured
	insecurePicker bool       // local scripts only: sign in as any client without a code

	mu     sync.Mutex
	codes  map[string]*authCode
	logins map[string]*pendingLogin
	sent   map[string][]time.Time
}

type authCode struct {
	clientID    string
	redirectURI string
	challenge   string
	nonce       string
	sub         string
	expires     time.Time
}

func NewIdP(issuer, clientID, clientSecret string, redirects []string, st *State) (*IdP, error) {
	return NewIdPWithKeyFile(issuer, clientID, clientSecret, redirects, st, "")
}

// NewIdPWithKeyFile persists the RSA signing key and deterministic kid at keyPath
// when non-empty, so restarts do not invalidate cached JWKS or issued id_tokens.
func NewIdPWithKeyFile(issuer, clientID, clientSecret string, redirects []string, st *State, keyPath string) (*IdP, error) {
	key, keyID, err := loadOrCreateRSAKey(keyPath)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, r := range redirects {
		allowed[r] = true
	}
	return &IdP{
		issuer: strings.TrimRight(issuer, "/"), clientID: clientID, clientSecret: clientSecret,
		redirects: allowed, state: st, key: key, keyID: keyID,
		now: time.Now, codes: map[string]*authCode{},
		logins: map[string]*pendingLogin{}, sent: map[string][]time.Time{},
	}, nil
}

func loadOrCreateRSAKey(path string) (*rsa.PrivateKey, string, error) {
	if path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			key, err := parseRSAPrivateKeyPEM(raw)
			if err != nil {
				return nil, "", fmt.Errorf("oidc key file %s: %w", path, err)
			}
			return key, rsaKeyID(&key.PublicKey), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, "", fmt.Errorf("read oidc key file %s: %w", path, err)
		}
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, "", err
	}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, "", fmt.Errorf("create oidc key dir: %w", err)
		}
		block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, pem.EncodeToMemory(block), 0o600); err != nil {
			return nil, "", fmt.Errorf("write oidc key file %s: %w", path, err)
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return nil, "", fmt.Errorf("save oidc key file %s: %w", path, err)
		}
	}
	return key, rsaKeyID(&key.PublicKey), nil
}

func parseRSAPrivateKeyPEM(raw []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("invalid PEM block")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rsaKey, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("key is not RSA")
	}
	return rsaKey, nil
}

func rsaKeyID(pub *rsa.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "sim-" + randomID(4)
	}
	sum := sha256.Sum256(der)
	return "sim-" + hex.EncodeToString(sum[:4])
}

func (p *IdP) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
}

func (p *IdP) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                p.issuer,
		"authorization_endpoint":                p.issuer + "/authorize",
		"token_endpoint":                        p.issuer + "/token",
		"jwks_uri":                              p.issuer + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      []string{"openid", "email", "profile"},
	})
}

func (p *IdP) jwks(w http.ResponseWriter, _ *http.Request) {
	pub := p.key.PublicKey
	writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": p.keyID,
		"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}}})
}

var loginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><link rel="icon" type="image/svg+xml" href="/favicon.svg"><title>Broker Simulator – Sign in</title>
<style>body{font-family:system-ui;max-width:560px;margin:40px auto;padding:0 16px}
button{padding:8px 14px;margin:4px 0;cursor:pointer}li{margin:6px 0}small{color:#666}</style></head>
<body><h2>Broker Simulator SSO</h2>
<p><small>Giả lập đăng nhập của sàn. Chọn khách để đăng nhập; id_token sẽ có <code>sub</code> = client_id.</small></p>
<form method="post">{{range $k, $v := .Hidden}}<input type="hidden" name="{{$k}}" value="{{$v}}">{{end}}
<ul>{{range .Clients}}<li><button name="client_id" value="{{.ClientID}}">{{.Name}}</button>
<small>{{.ClientID}} · {{.Email}}{{if .IsPartner}} · partner{{end}}{{if not .EmailVerified}} · email chưa xác minh{{end}}</small></li>
{{else}}<li><small>Chưa có khách. Tạo bằng POST /sim/clients hoặc POST /sim/seed.</small></li>{{end}}</ul>
</form></body></html>`))

// authorize signs a client in with a code sent to their email. With the
// insecure picker (local only) it lists the clients and honours login_hint.
func (p *IdP) authorize(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	q := r.Form
	redirectURI := q.Get("redirect_uri")
	switch {
	case q.Get("client_id") != p.clientID && r.Method == http.MethodGet:
		http.Error(w, "unknown client_id", http.StatusBadRequest)
		return
	case !p.redirects[redirectURI]:
		// Never redirect to an unregistered URI (that would leak the code).
		http.Error(w, "redirect_uri is not registered", http.StatusBadRequest)
		return
	case q.Get("response_type") != "code":
		http.Error(w, "response_type must be code", http.StatusBadRequest)
		return
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		http.Error(w, "PKCE (S256) is required", http.StatusBadRequest)
		return
	}

	// Every form carries the OIDC client_id as "oidc_client_id"; the picker's
	// button uses "client_id" for the chosen broker client.
	if r.Method == http.MethodPost && r.PostForm.Get("oidc_client_id") != p.clientID {
		http.Error(w, "unknown client_id", http.StatusBadRequest)
		return
	}
	hidden := map[string]string{"oidc_client_id": p.clientID}
	for _, k := range []string{"redirect_uri", "response_type", "state", "nonce", "code_challenge", "code_challenge_method", "scope"} {
		hidden[k] = q.Get(k)
	}
	sub := ""
	if p.insecurePicker {
		sub = q.Get("login_hint")
		if r.Method == http.MethodPost {
			sub = r.PostForm.Get("client_id")
		}
		if sub == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = loginPage.Execute(w, map[string]any{"Clients": p.state.ClientList(), "Hidden": hidden})
			return
		}
	} else {
		var done bool
		if sub, done = p.emailLogin(w, r, hidden); !done {
			return
		}
	}
	if _, ok := p.state.Client(sub); !ok {
		http.Error(w, "unknown client "+sub, http.StatusBadRequest)
		return
	}

	code := randomID(24)
	p.mu.Lock()
	p.codes[code] = &authCode{
		clientID: p.clientID, redirectURI: redirectURI, challenge: q.Get("code_challenge"),
		nonce: q.Get("nonce"), sub: sub, expires: p.now().Add(5 * time.Minute),
	}
	p.mu.Unlock()

	target, _ := url.Parse(redirectURI)
	rq := target.Query()
	rq.Set("code", code)
	rq.Set("state", q.Get("state"))
	target.RawQuery = rq.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (p *IdP) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	id, secret, basic := r.BasicAuth()
	if !basic {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != p.clientID || subtle.ConstantTimeCompare([]byte(secret), []byte(p.clientSecret)) != 1 {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	if r.PostForm.Get("grant_type") != "authorization_code" {
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}

	// Codes are single use: taken out before any check.
	p.mu.Lock()
	ac := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code"))
	p.mu.Unlock()

	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	switch {
	case ac == nil || p.now().After(ac.expires):
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	case ac.redirectURI != r.PostForm.Get("redirect_uri"):
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	case base64.RawURLEncoding.EncodeToString(sum[:]) != ac.challenge:
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}

	client, ok := p.state.Client(ac.sub)
	if !ok {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	now := p.now()
	idToken := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": p.issuer, "sub": client.ClientID, "aud": p.clientID,
		"iat": now.Unix(), "exp": now.Add(10 * time.Minute).Unix(), "nonce": ac.nonce,
		"email": client.Email, "email_verified": client.EmailVerified, "name": client.Name,
	})
	idToken.Header["kid"] = p.keyID
	signed, err := idToken.SignedString(p.key)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": randomID(24), "token_type": "Bearer", "expires_in": 600, "id_token": signed,
	})
}

func oauthError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
