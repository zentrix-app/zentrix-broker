// Command broker-sim simulates a forex broker for local development, until
// Zentrix is connected to a real one. It plays the three broker roles of the
// data contract (docs/business/broker-data-contract.md):
//
//   - SSO: an OpenID Connect provider (Authorization Code + PKCE);
//   - push: signed webhooks (clients, accounts, trades) to broker-svc;
//   - pull: GET /statements?date= for the daily statement, with clawbacks.
//
// Usage:
//
//	broker-sim setup            write .sim.env and .sim-seed.sql (tenant + dev admin)
//	broker-sim                  run the simulator (reads SIM_* env, see .sim.env)
//	broker-sim login <client>   sign a broker client in to auth-svc end to end
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "setup":
		err = setup(args)
	case "login":
		err = login(args)
	default:
		err = fmt.Errorf("unknown command %q (serve | setup | login)", cmd)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func serve() error {
	addr := env("SIM_ADDR", "127.0.0.1:9100")
	issuer := env("SIM_ISSUER", "http://localhost:9100")
	secret := os.Getenv("SIM_WEBHOOK_SECRET")
	token := os.Getenv("SIM_STATEMENT_TOKEN")
	if len(secret) < 32 || token == "" {
		return errors.New("SIM_WEBHOOK_SECRET (>= 32 chars) and SIM_STATEMENT_TOKEN are required: run `make sim-setup` and load .sim.env")
	}
	adminToken := os.Getenv("SIM_ADMIN_TOKEN")
	if err := checkAdminToken(adminToken); err != nil {
		return err
	}
	// Only a proxy on this machine may reach the simulator.
	if host, _, err := net.SplitHostPort(addr); err != nil || !(host == "127.0.0.1" || host == "localhost" || host == "::1") {
		return fmt.Errorf("SIM_ADDR must be a loopback address, got %q", addr)
	}

	stateFile := env("SIM_STATE_FILE", ".sim-state.json")
	state, err := LoadState(stateFile)
	if err != nil {
		return err
	}
	keyFile := os.Getenv("SIM_OIDC_KEY_FILE")
	if keyFile == "" && stateFile != "" {
		keyFile = filepath.Join(filepath.Dir(stateFile), ".sim-oidc-key.pem")
	}
	idp, err := NewIdPWithKeyFile(issuer, env("SIM_CLIENT_ID", "zentrix-local"), os.Getenv("SIM_CLIENT_SECRET"),
		strings.Split(env("SIM_REDIRECT_URIS", "http://localhost:3000/auth/sso/callback"), ","), state, keyFile)
	if err != nil {
		return err
	}
	local := os.Getenv("SIM_INSECURE_LOGIN") == "true"
	idp.trustsHint = local
	admin, err := newEmailAdmin(os.Getenv("EMAIL_ADMIN_URL"), os.Getenv("EMAIL_SERVICE_TOKEN"))
	if err != nil {
		return err
	}
	if key := os.Getenv("RESEND_API_KEY"); key != "" {
		idp.sendCode = resendSender(&http.Client{Timeout: 15 * time.Second}, resendURL, key, env("RESEND_FROM", "Zentrix <onboarding@resend.dev>"), admin)
	}
	if local && idp.sendCode == nil {
		idp.sendCode = func(_ context.Context, m loginMail) error {
			log.Printf("sign-in code for %s: %s", m.to, m.code)
			return nil
		}
	}
	switch {
	case local:
		log.Print("WARNING: SIM_INSECURE_LOGIN=true, anyone can sign in as any client and control /sim/*; never use it on a public host")
	case idp.sendCode == nil:
		log.Print("sign-in is off: set RESEND_API_KEY to email codes, or SIM_INSECURE_LOGIN=true for local scripts")
	}
	seedEmails, err := parseSeedEmails(os.Getenv("SIM_SEED_EMAILS"))
	if err != nil {
		return err
	}
	operators, err := parseOperators(os.Getenv("SIM_OPERATOR_EMAILS"))
	if err != nil {
		return err
	}
	broker := &Broker{
		operators:      operators,
		idp:            idp,
		seedEmails:     seedEmails,
		adminToken:     adminToken,
		openControls:   local && adminToken == "",
		state:          state,
		webhookURL:     env("SIM_WEBHOOK_URL", "http://localhost:8082/api/v1/brokers/webhooks/sim"),
		webhookSecret:  []byte(secret),
		statementToken: token,
		http:           &http.Client{Timeout: 30 * time.Second},
		now:            time.Now,
	}

	if adminToken == "" && len(operators) == 0 && !local {
		log.Print("/sim/* is off: set SIM_OPERATOR_EMAILS or SIM_ADMIN_TOKEN (>= 32 characters)")
	}

	mux := http.NewServeMux()
	idp.onRegistered = broker.announce
	idp.Register(mux)
	broker.Register(mux)
	broker.RegisterMember(mux, idp)

	// Local CORS handler for development & Vite dev server
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Zentrix-Timestamp, X-Zentrix-Signature")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
	})

	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}

	if vault, err := payoutVault(); err != nil {
		return err
	} else if vault != nil {
		broker.vault = vault
		log.Printf("rebate payout on: vault %s, relayer %s, chain %s", vault.vault.Hex(), vault.from.Hex(), vault.chainID)
	}

	runCtx, stopRun := context.WithCancel(context.Background())
	defer stopRun()
	go broker.Run(runCtx)
	go broker.watchPayouts(runCtx)

	go func() {
		log.Printf("broker-sim on http://%s (issuer %s, webhooks -> %s)", addr, issuer, broker.hookURL())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}

// login signs a broker client in to auth-svc without a browser: it runs the
// same Authorization Code + PKCE flow the frontend would, using login_hint to
// skip the emailed code (needs SIM_INSECURE_LOGIN=true), and prints the Zentrix tokens.
func login(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	authURL := fs.String("auth", env("SIM_AUTH_URL", "http://localhost:8080"), "auth-svc base URL")
	tenant := fs.String("tenant", env("SIM_BROKER_CODE", "sim"), "tenant code")
	redirect := fs.String("redirect", strings.Split(env("SIM_REDIRECT_URIS", "http://localhost:3000/auth/sso/callback"), ",")[0], "frontend redirect_uri")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: broker-sim login [-auth URL] [-tenant code] <client_id>")
	}
	out, err := runLogin(context.Background(), &http.Client{Timeout: 30 * time.Second}, *authURL, *tenant, *redirect, fs.Arg(0))
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

// payoutVault connects to the testnet vault when SIM_PAYOUT_* is set; unset keeps payouts off.
func payoutVault() (*vaultClient, error) {
	cfg := VaultConfig{RPCURL: os.Getenv("SIM_PAYOUT_RPC_URL"), Vault: os.Getenv("SIM_PAYOUT_VAULT"),
		PrivateKey: os.Getenv("SIM_PAYOUT_PRIVATE_KEY"), Explorer: env("SIM_PAYOUT_EXPLORER", "https://testnet.bscscan.com")}
	if cfg.RPCURL == "" && cfg.Vault == "" && cfg.PrivateKey == "" {
		return nil, nil
	}
	if cfg.RPCURL == "" || cfg.Vault == "" || cfg.PrivateKey == "" {
		return nil, errors.New("rebate payout needs SIM_PAYOUT_RPC_URL, SIM_PAYOUT_VAULT and SIM_PAYOUT_PRIVATE_KEY together")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return newVaultClient(ctx, cfg)
}
