package main

import (
	"context"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/shopspring/decimal"
)

var (
	alice = common.HexToAddress("0x3996d1e25b279a7e48e2fa831813a61866c66eb7")
	mallo = common.HexToAddress("0x000000000000000000000000000000000000beef")
	t0    = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
)

type fakeChain struct {
	head      uint64
	logs      []types.Log
	paused    bool
	pauses    int
	pauseErr  error
	logsCalls [][2]uint64
}

func (f *fakeChain) Head(context.Context) (uint64, error) { return f.head, nil }

func (f *fakeChain) Logs(_ context.Context, from, to uint64) ([]types.Log, error) {
	f.logsCalls = append(f.logsCalls, [2]uint64{from, to})
	var out []types.Log
	for _, l := range f.logs {
		if l.BlockNumber >= from && l.BlockNumber <= to {
			out = append(out, l)
		}
	}
	return out, nil
}

func (f *fakeChain) BlockTime(context.Context, uint64) (time.Time, error) { return t0, nil }

func (f *fakeChain) Paused(context.Context) (bool, error) { return f.paused, nil }

func (f *fakeChain) Pause(context.Context) (common.Hash, error) {
	f.pauses++
	if f.pauseErr != nil {
		return common.Hash{}, f.pauseErr
	}
	f.paused = true
	return common.HexToHash("0x01"), nil
}

type fakeLedger struct {
	payouts map[common.Hash]LedgerPayout
	err     error
}

func (f *fakeLedger) Payouts(context.Context) (map[common.Hash]LedgerPayout, error) {
	return f.payouts, f.err
}

type fakeAlerts struct{ msgs []string }

func (f *fakeAlerts) Alert(_ context.Context, msg string) { f.msgs = append(f.msgs, msg) }

func paidOut(block uint64, id string, to common.Address, gross string) types.Log {
	data := make([]byte, 128)
	decimal.RequireFromString(gross).Shift(6).BigInt().FillBytes(data[:32])
	return types.Log{BlockNumber: block, Data: data,
		Topics: []common.Hash{topicPaidOut, common.HexToHash(id), common.BytesToHash(to.Bytes())}}
}

func newTestWatchdog(t *testing.T, chain *fakeChain, ledger *fakeLedger) (*Watchdog, *fakeAlerts) {
	alerts := &fakeAlerts{}
	w := &Watchdog{chain: chain, ledger: ledger, alert: alerts, decimals: 6,
		volumeLimit: big.NewInt(300_000_000), confirmations: 3, maxRange: 1000,
		statePath: filepath.Join(t.TempDir(), "state.json"), now: func() time.Time { return t0 }}
	w.state.LastBlock = 100
	return w, alerts
}

func ledgerOf(ps ...LedgerPayout) *fakeLedger {
	m := map[common.Hash]LedgerPayout{}
	for _, p := range ps {
		m[common.HexToHash(p.PayoutID)] = p
	}
	return &fakeLedger{payouts: m}
}

func TestKnownPayoutPassesAndCursorMoves(t *testing.T) {
	chain := &fakeChain{head: 110, logs: []types.Log{paidOut(105, "0xaa", alice, "40")}}
	w, alerts := newTestWatchdog(t, chain, ledgerOf(LedgerPayout{PayoutID: "0xaa", Wallet: alice.Hex(), Gross: decimal.NewFromInt(40)}))
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if chain.pauses != 0 || len(alerts.msgs) != 0 {
		t.Fatalf("a payout matching the ledger must pass: pauses=%d alerts=%v", chain.pauses, alerts.msgs)
	}
	if w.state.LastBlock != 107 {
		t.Fatalf("cursor = %d, want head-confirmations = 107", w.state.LastBlock)
	}
}

func TestUnknownOrMismatchedPayoutPauses(t *testing.T) {
	known := LedgerPayout{PayoutID: "0xaa", Wallet: alice.Hex(), Gross: decimal.NewFromInt(40)}
	for name, lg := range map[string]types.Log{
		"not in ledger":   paidOut(105, "0xbb", alice, "40"),
		"other recipient": paidOut(105, "0xaa", mallo, "40"),
		"other amount":    paidOut(105, "0xaa", alice, "400"),
	} {
		t.Run(name, func(t *testing.T) {
			chain := &fakeChain{head: 110, logs: []types.Log{lg}}
			w, alerts := newTestWatchdog(t, chain, ledgerOf(known))
			if err := w.Tick(context.Background()); err != nil {
				t.Fatal(err)
			}
			if chain.pauses != 1 || !chain.paused || len(alerts.msgs) != 1 || !strings.Contains(alerts.msgs[0], "vault paused") {
				t.Fatalf("must pause and alert: pauses=%d alerts=%v", chain.pauses, alerts.msgs)
			}
		})
	}
}

func TestVolumeAboveLimitPauses(t *testing.T) {
	var logs []types.Log
	ledger := ledgerOf()
	for i, id := range []string{"0x1", "0x2", "0x3", "0x4"} {
		logs = append(logs, paidOut(uint64(101+i), id, alice, "90"))
		ledger.payouts[common.HexToHash(id)] = LedgerPayout{PayoutID: id, Wallet: alice.Hex(), Gross: decimal.NewFromInt(90)}
	}
	chain := &fakeChain{head: 110, logs: logs}
	w, alerts := newTestWatchdog(t, chain, ledger)
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if chain.pauses != 1 || len(alerts.msgs) != 1 || !strings.Contains(alerts.msgs[0], "360") {
		t.Fatalf("360 in an hour is above 300 and must pause: pauses=%d alerts=%v", chain.pauses, alerts.msgs)
	}
	// Old volume alone must not re-alert on later quiet ticks.
	chain.head = 120
	if err := w.Tick(context.Background()); err != nil || len(alerts.msgs) != 1 {
		t.Fatalf("quiet tick re-alerted: %v %v", err, alerts.msgs)
	}
}

func TestLedgerOutageHoldsCursor(t *testing.T) {
	chain := &fakeChain{head: 110, logs: []types.Log{paidOut(105, "0xaa", alice, "40")}}
	w, _ := newTestWatchdog(t, chain, &fakeLedger{err: errors.New("down")})
	if err := w.Tick(context.Background()); err == nil {
		t.Fatal("a payout that cannot be reconciled must not be skipped")
	}
	if w.state.LastBlock != 100 || chain.pauses != 0 {
		t.Fatalf("cursor moved or paused on a ledger outage: %d %d", w.state.LastBlock, chain.pauses)
	}
}

func TestLedgerOutageDoesNotDisableTheVolumeLimit(t *testing.T) {
	chain := &fakeChain{head: 110, logs: []types.Log{paidOut(105, "0xaa", alice, "301")}}
	w, alerts := newTestWatchdog(t, chain, &fakeLedger{err: errors.New("down")})
	for range 2 {
		if err := w.Tick(context.Background()); err == nil || w.state.LastBlock != 100 {
			t.Fatalf("the payout still has to be reconciled: err=%v cursor=%d", err, w.state.LastBlock)
		}
	}
	if chain.pauses != 1 || len(alerts.msgs) != 1 || !strings.Contains(alerts.msgs[0], "above the 300 limit") {
		t.Fatalf("want one pause and one alert: pauses=%d alerts=%v", chain.pauses, alerts.msgs)
	}
}

func TestErrorsNeverShowTheRPCKey(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	_, err := dialChain(context.Background(), closed.URL+"/v3/s3cr3t", alice.Hex(), "")
	if err == nil {
		t.Fatal("dialled a closed server")
	}
	if got := describe(err); strings.Contains(got, "s3cr3t") || !strings.Contains(got, closed.URL) {
		t.Fatalf("logged %q", got)
	}
	// A ledger outage and a failed pause are reported as one error with two URLs.
	_, ledgerErr := http.Get(closed.URL + "/payouts")
	if got := describe(errors.Join(ledgerErr, err)); strings.Contains(got, "s3cr3t") {
		t.Fatalf("logged %q", got)
	}
}

func TestFailedPauseIsRetried(t *testing.T) {
	chain := &fakeChain{head: 110, logs: []types.Log{paidOut(105, "0xbb", alice, "40")}, pauseErr: errors.New("no gas")}
	w, alerts := newTestWatchdog(t, chain, ledgerOf())
	if err := w.Tick(context.Background()); err == nil || w.state.LastBlock != 100 {
		t.Fatalf("failed pause must keep the cursor: err=%v cursor=%d", err, w.state.LastBlock)
	}
	if !strings.Contains(alerts.msgs[0], "PAUSE FAILED") {
		t.Fatalf("alert must say the pause failed: %v", alerts.msgs)
	}
	chain.pauseErr = nil
	if err := w.Tick(context.Background()); err != nil || chain.pauses != 2 || !chain.paused {
		t.Fatalf("retry must pause: err=%v pauses=%d", err, chain.pauses)
	}
}

func TestAdminEventsAlertWithoutPausing(t *testing.T) {
	role := roleNames
	var relayer common.Hash
	for h, n := range role {
		if n == "RELAYER_ROLE" {
			relayer = h
		}
	}
	var granted common.Hash
	for h, n := range adminEvents {
		if n == "RoleGranted" {
			granted = h
		}
	}
	chain := &fakeChain{head: 110, logs: []types.Log{{BlockNumber: 104,
		Topics: []common.Hash{granted, relayer, common.BytesToHash(mallo.Bytes()), common.BytesToHash(alice.Bytes())}}}}
	w, alerts := newTestWatchdog(t, chain, ledgerOf())
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if chain.pauses != 0 || len(alerts.msgs) != 1 || !strings.Contains(alerts.msgs[0], "RoleGranted RELAYER_ROLE "+mallo.Hex()) {
		t.Fatalf("role grant must alert only: pauses=%d alerts=%v", chain.pauses, alerts.msgs)
	}
}

func TestFirstRunStartsAtHeadAndStatePersists(t *testing.T) {
	chain := &fakeChain{head: 5000}
	w, _ := newTestWatchdog(t, chain, ledgerOf())
	w.state.LastBlock = 0
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(chain.logsCalls) != 0 || w.state.LastBlock != 4997 {
		t.Fatalf("first run must start at the confirmed head without scanning history: %v %d", chain.logsCalls, w.state.LastBlock)
	}
	again := &Watchdog{statePath: w.statePath}
	if err := again.loadState(); err != nil || again.state.LastBlock != 4997 {
		t.Fatalf("state not persisted: %v %d", err, again.state.LastBlock)
	}
}
