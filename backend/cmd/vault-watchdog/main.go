// Command vault-watchdog pauses ZentrixRebateVault when an on-chain payout is not in a ledger or volume spikes.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shopspring/decimal"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rpcURL := env("WATCHDOG_RPC_URL", os.Getenv("SIM_PAYOUT_RPC_URL"))
	vault := env("WATCHDOG_VAULT", os.Getenv("SIM_PAYOUT_VAULT"))
	if rpcURL == "" || vault == "" {
		// Idle instead of exiting so compose does not restart-loop where no vault is configured.
		log.Print("vault-watchdog: WATCHDOG_RPC_URL / WATCHDOG_VAULT not set; idle")
		<-ctx.Done()
		return
	}
	alert := newAlerter(os.Getenv("WATCHDOG_TELEGRAM_BOT_TOKEN"), os.Getenv("WATCHDOG_TELEGRAM_CHAT_ID"), os.Getenv("WATCHDOG_TELEGRAM_THREAD_ID"))

	var chain *ethChain
	for {
		var err error
		if chain, err = dialChain(ctx, rpcURL, vault, os.Getenv("WATCHDOG_PAUSER_PRIVATE_KEY")); err == nil {
			break
		}
		log.Printf("vault-watchdog: %s; retrying", describe(err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
	limit := decimal.RequireFromString(env("WATCHDOG_HOURLY_LIMIT", "300"))
	ledger, err := newHTTPLedger(env("WATCHDOG_LEDGER_URLS", "http://127.0.0.1:9100/sim/payouts"),
		os.Getenv("WATCHDOG_LEDGER_TOKENS"), os.Getenv("SIM_ADMIN_TOKEN"))
	if err != nil {
		log.Fatalf("vault-watchdog: %v", err)
	}
	w := &Watchdog{
		chain:         chain,
		ledger:        ledger,
		alert:         alert,
		decimals:      chain.decimals,
		volumeLimit:   limit.Shift(chain.decimals).BigInt(),
		confirmations: uint64(envInt("WATCHDOG_CONFIRMATIONS", 3)),
		maxRange:      uint64(envInt("WATCHDOG_MAX_BLOCK_RANGE", 1000)),
		statePath:     env("WATCHDOG_STATE_FILE", "/app/data/.watchdog-state.json"),
		now:           time.Now,
	}
	if err := w.loadState(); err != nil {
		log.Fatalf("vault-watchdog: state: %v", err)
	}
	log.Printf("vault-watchdog: watching %s from block %d, pauser=%s, hourly limit %s", chain.vault.Hex(), w.state.LastBlock, chain.pauserLabel(), limit)

	every := time.Duration(envInt("WATCHDOG_POLL_SECONDS", 5)) * time.Second
	failures := 0
	for {
		if err := w.Tick(ctx); err != nil {
			failures++
			log.Printf("vault-watchdog: %s", describe(err))
			// A watchdog that cannot see the chain or the ledger must say so, not stay silent.
			if failures == 12 {
				alert.Alert(ctx, "vault-watchdog is blind: "+describe(err))
			}
		} else {
			failures = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil && n > 0 {
		return n
	}
	return fallback
}
