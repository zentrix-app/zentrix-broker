package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/shopspring/decimal"
)

// volumeWindow is the rolling window the payout volume limit applies to.
const volumeWindow = time.Hour

var (
	topicPaidOut = crypto.Keccak256Hash([]byte("PaidOut(bytes32,address,uint256,uint256,uint256,uint256)"))
	// adminEvents are vault changes that never pause but always alert.
	adminEvents = map[common.Hash]string{
		crypto.Keccak256Hash([]byte("RoleGranted(bytes32,address,address)")):  "RoleGranted",
		crypto.Keccak256Hash([]byte("RoleRevoked(bytes32,address,address)")):  "RoleRevoked",
		crypto.Keccak256Hash([]byte("PayoutLimitsChanged(uint256,uint256)")):  "PayoutLimitsChanged",
		crypto.Keccak256Hash([]byte("AdminTransferStarted(address,address)")): "AdminTransferStarted",
		crypto.Keccak256Hash([]byte("AdminTransferCancelled(address)")):       "AdminTransferCancelled",
		crypto.Keccak256Hash([]byte("AdminTransferred(address,address)")):     "AdminTransferred",
		crypto.Keccak256Hash([]byte("PausedStateChanged(bool)")):              "PausedStateChanged",
		crypto.Keccak256Hash([]byte("TreasuryWithdrawn(address,uint256)")):    "TreasuryWithdrawn",
		crypto.Keccak256Hash([]byte("ExcessRescued(address,uint256)")):        "ExcessRescued",
		crypto.Keccak256Hash([]byte("FeeRecipientsChanged(address,address)")): "FeeRecipientsChanged",
	}
	roleNames = map[common.Hash]string{
		{}: "DEFAULT_ADMIN_ROLE",
		crypto.Keccak256Hash([]byte("RELAYER_ROLE")): "RELAYER_ROLE",
		crypto.Keccak256Hash([]byte("PAUSER_ROLE")):  "PAUSER_ROLE",
		crypto.Keccak256Hash([]byte("FUNDER_ROLE")):  "FUNDER_ROLE",
	}
)

// Chain is the part of the vault the watchdog reads and the one write it may make: pause.
type Chain interface {
	Head(ctx context.Context) (uint64, error)
	Logs(ctx context.Context, from, to uint64) ([]types.Log, error)
	BlockTime(ctx context.Context, block uint64) (time.Time, error)
	Paused(ctx context.Context) (bool, error)
	Pause(ctx context.Context) (common.Hash, error)
}

// LedgerPayout is a payout the paying service says it made.
type LedgerPayout struct {
	PayoutID string          `json:"payout_id"`
	Wallet   string          `json:"wallet"`
	Gross    decimal.Decimal `json:"gross"`
}

// Ledger returns every payout the paying services recorded, by vault payout id.
type Ledger interface {
	Payouts(ctx context.Context) (map[common.Hash]LedgerPayout, error)
}

type Alerter interface {
	Alert(ctx context.Context, msg string)
}

// paidEntry is one on-chain payout kept for the rolling volume check.
type paidEntry struct {
	At    time.Time `json:"at"`
	Gross string    `json:"gross"` // token units
}

// watchState survives restarts so no block is skipped and the volume window stays whole.
type watchState struct {
	LastBlock uint64      `json:"last_block"`
	Recent    []paidEntry `json:"recent"`
}

type Watchdog struct {
	chain         Chain
	ledger        Ledger
	alert         Alerter
	decimals      int32
	volumeLimit   *big.Int // token units per volumeWindow
	confirmations uint64
	maxRange      uint64
	statePath     string
	state         watchState
	now           func() time.Time
}

func (w *Watchdog) loadState() error {
	raw, err := os.ReadFile(w.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, &w.state)
}

func (w *Watchdog) saveState() error {
	if w.statePath == "" {
		return nil
	}
	raw, err := json.Marshal(w.state)
	if err != nil {
		return err
	}
	tmp := w.statePath + ".tmp"
	if err := os.MkdirAll(filepath.Dir(w.statePath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, w.statePath)
}

// Tick checks the next confirmed block range; the cursor only moves once the range is fully checked.
func (w *Watchdog) Tick(ctx context.Context) error {
	head, err := w.chain.Head(ctx)
	if err != nil {
		return fmt.Errorf("head: %w", err)
	}
	if head < w.confirmations {
		return nil
	}
	safe := head - w.confirmations
	if w.state.LastBlock == 0 {
		w.state.LastBlock = safe
		return w.saveState()
	}
	from := w.state.LastBlock + 1
	if from > safe {
		return nil
	}
	to := min(safe, from+w.maxRange-1)
	logs, err := w.chain.Logs(ctx, from, to)
	if err != nil {
		return fmt.Errorf("logs %d-%d: %w", from, to, err)
	}
	var ledger map[common.Hash]LedgerPayout
	var ledgerErr error
	var violations, notes []string
	recent := append([]paidEntry(nil), w.state.Recent...)
	for _, lg := range logs {
		if len(lg.Topics) == 0 {
			continue
		}
		if name, ok := adminEvents[lg.Topics[0]]; ok {
			notes = append(notes, describeAdminEvent(name, lg))
			continue
		}
		if lg.Topics[0] != topicPaidOut {
			continue
		}
		if len(lg.Topics) < 3 || len(lg.Data) < 32 {
			violations = append(violations, fmt.Sprintf("malformed PaidOut log in tx %s", lg.TxHash.Hex()))
			continue
		}
		if ledger == nil && ledgerErr == nil {
			ledger, ledgerErr = w.ledger.Payouts(ctx)
		}
		id, recipient, gross := lg.Topics[1], common.BytesToAddress(lg.Topics[2].Bytes()), new(big.Int).SetBytes(lg.Data[:32])
		at, err := w.chain.BlockTime(ctx, lg.BlockNumber)
		if err != nil {
			return fmt.Errorf("block %d time: %w", lg.BlockNumber, err)
		}
		recent = append(recent, paidEntry{At: at, Gross: gross.String()})
		if ledgerErr != nil {
			continue
		}
		if v := w.reconcile(ledger, id, recipient, gross, lg.TxHash); v != "" {
			violations = append(violations, v)
		}
	}
	newPayouts := len(recent) > len(w.state.Recent)
	recent = pruneRecent(recent, w.now().Add(-volumeWindow))
	if vol := sumRecent(recent); newPayouts && vol.Cmp(w.volumeLimit) > 0 {
		violations = append(violations, fmt.Sprintf("paid %s in the last %s, above the %s limit",
			w.amount(vol), volumeWindow, w.amount(w.volumeLimit)))
	}
	if ledgerErr != nil {
		return errors.Join(fmt.Errorf("ledger: %w", ledgerErr), w.respondWithoutLedger(ctx, violations))
	}
	for _, n := range notes {
		w.alert.Alert(ctx, "vault admin event: "+n)
	}
	if len(violations) > 0 {
		if err := w.respond(ctx, violations); err != nil {
			return err // keep the cursor so the next tick tries to pause again
		}
	}
	w.state.LastBlock, w.state.Recent = to, recent
	return w.saveState()
}

// reconcile returns why an on-chain payout disagrees with the ledger, or "".
func (w *Watchdog) reconcile(ledger map[common.Hash]LedgerPayout, id common.Hash, to common.Address, gross *big.Int, tx common.Hash) string {
	lp, ok := ledger[id]
	if !ok {
		return fmt.Sprintf("payout %s of %s to %s (tx %s) is in no ledger", id.Hex(), w.amount(gross), to.Hex(), tx.Hex())
	}
	if !common.IsHexAddress(lp.Wallet) || common.HexToAddress(lp.Wallet) != to {
		return fmt.Sprintf("payout %s went to %s, ledger says %s (tx %s)", id.Hex(), to.Hex(), lp.Wallet, tx.Hex())
	}
	if want := lp.Gross.Shift(w.decimals).BigInt(); want.Cmp(gross) != 0 {
		return fmt.Sprintf("payout %s paid %s, ledger says %s (tx %s)", id.Hex(), w.amount(gross), lp.Gross, tx.Hex())
	}
	return ""
}

// respondWithoutLedger acts on what needs no ledger, such as the volume limit. The cursor stays, so the same violations
// come back every tick; an already paused vault is not reported again until the ledger is back.
func (w *Watchdog) respondWithoutLedger(ctx context.Context, violations []string) error {
	if len(violations) == 0 {
		return nil
	}
	if paused, err := w.chain.Paused(ctx); err == nil && paused {
		return nil
	}
	return w.respond(ctx, violations)
}

// respond pauses the vault, unless it already is, and reports what it found; it errs if the vault may still be open.
func (w *Watchdog) respond(ctx context.Context, violations []string) error {
	msg := "VAULT ALERT\n- " + strings.Join(violations, "\n- ")
	paused, err := w.chain.Paused(ctx)
	switch {
	case err != nil:
		err = fmt.Errorf("read paused state: %w", err)
	case paused:
		msg += "\nvault is already paused"
	default:
		var tx common.Hash
		if tx, err = w.chain.Pause(ctx); err != nil {
			err = fmt.Errorf("pause: %w", err)
		} else {
			msg += "\nvault paused in tx " + tx.Hex()
		}
	}
	if err != nil {
		msg += "\nPAUSE FAILED: " + describe(err)
	}
	w.alert.Alert(ctx, msg)
	return err
}

func (w *Watchdog) amount(units *big.Int) string {
	return decimal.NewFromBigInt(units, -w.decimals).String()
}

func pruneRecent(in []paidEntry, since time.Time) []paidEntry {
	out := in[:0]
	for _, e := range in {
		if !e.At.Before(since) {
			out = append(out, e)
		}
	}
	return out
}

func sumRecent(in []paidEntry) *big.Int {
	sum := new(big.Int)
	for _, e := range in {
		if n, ok := new(big.Int).SetString(e.Gross, 10); ok {
			sum.Add(sum, n)
		}
	}
	return sum
}

func describeAdminEvent(name string, lg types.Log) string {
	parts := []string{name}
	for i, t := range lg.Topics[1:] {
		if role, ok := roleNames[t]; ok && i == 0 && strings.HasPrefix(name, "Role") {
			parts = append(parts, role)
			continue
		}
		parts = append(parts, common.BytesToAddress(t.Bytes()).Hex())
	}
	return fmt.Sprintf("%s (tx %s)", strings.Join(parts, " "), lg.TxHash.Hex())
}
