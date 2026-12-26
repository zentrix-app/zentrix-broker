package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

const watchABI = `[
 {"type":"function","name":"pause","stateMutability":"nonpayable","inputs":[],"outputs":[]},
 {"type":"function","name":"paused","stateMutability":"view","inputs":[],"outputs":[{"type":"bool"}]},
 {"type":"function","name":"token","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"type":"function","name":"decimals","stateMutability":"view","inputs":[],"outputs":[{"type":"uint8"}]},
 {"type":"function","name":"admin","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"type":"function","name":"hasRole","stateMutability":"view","inputs":[{"type":"bytes32"},{"type":"address"}],"outputs":[{"type":"bool"}]}
]`

// pauseGasLimit covers pause() with margin.
const pauseGasLimit = 100_000

type ethChain struct {
	rpc      *ethclient.Client
	abi      abi.ABI
	vault    common.Address
	chainID  *big.Int
	decimals int32
	key      *ecdsa.PrivateKey // nil: alert only
}

func dialChain(ctx context.Context, rpcURL, vault, pauserKey string) (*ethChain, error) {
	if !common.IsHexAddress(vault) {
		return nil, fmt.Errorf("vault %q is not an address", vault)
	}
	parsed, err := abi.JSON(strings.NewReader(watchABI))
	if err != nil {
		return nil, err
	}
	rpc, err := ethclient.DialContext(ctx, rpcURL)
	if err != nil {
		return nil, fmt.Errorf("dial rpc: %w", err)
	}
	c := &ethChain{rpc: rpc, abi: parsed, vault: common.HexToAddress(vault)}
	if c.chainID, err = rpc.ChainID(ctx); err != nil {
		return nil, fmt.Errorf("chain id: %w", err)
	}
	var token common.Address
	if err := c.call(ctx, c.vault, &token, "token"); err != nil {
		return nil, fmt.Errorf("vault token: %w", err)
	}
	var dec uint8
	if err := c.call(ctx, token, &dec, "decimals"); err != nil {
		return nil, fmt.Errorf("token decimals: %w", err)
	}
	c.decimals = int32(dec)
	if pauserKey == "" {
		return c, nil
	}
	if c.key, err = crypto.HexToECDSA(strings.TrimPrefix(strings.TrimSpace(pauserKey), "0x")); err != nil {
		return nil, errors.New("WATCHDOG_PAUSER_PRIVATE_KEY is not a valid private key")
	}
	from := crypto.PubkeyToAddress(c.key.PublicKey)
	var isPauser bool
	if err := c.call(ctx, c.vault, &isPauser, "hasRole", crypto.Keccak256Hash([]byte("PAUSER_ROLE")), from); err != nil {
		return nil, err
	}
	if !isPauser {
		log.Printf("vault-watchdog: %s has no PAUSER_ROLE; it will alert but cannot pause", from.Hex())
	}
	return c, nil
}

func (c *ethChain) pauserLabel() string {
	if c.key == nil {
		return "none (alert only)"
	}
	return crypto.PubkeyToAddress(c.key.PublicKey).Hex()
}

func (c *ethChain) Head(ctx context.Context) (uint64, error) { return c.rpc.BlockNumber(ctx) }

func (c *ethChain) Logs(ctx context.Context, from, to uint64) ([]types.Log, error) {
	return c.rpc.FilterLogs(ctx, ethereum.FilterQuery{
		FromBlock: new(big.Int).SetUint64(from), ToBlock: new(big.Int).SetUint64(to), Addresses: []common.Address{c.vault}})
}

func (c *ethChain) BlockTime(ctx context.Context, block uint64) (time.Time, error) {
	h, err := c.rpc.HeaderByNumber(ctx, new(big.Int).SetUint64(block))
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(int64(h.Time), 0), nil
}

func (c *ethChain) Paused(ctx context.Context) (bool, error) {
	var paused bool
	err := c.call(ctx, c.vault, &paused, "paused")
	return paused, err
}

// Pause dry-runs, sends and waits for pause(); the watchdog never signs anything else.
func (c *ethChain) Pause(ctx context.Context) (common.Hash, error) {
	if c.key == nil {
		return common.Hash{}, errors.New("no WATCHDOG_PAUSER_PRIVATE_KEY")
	}
	data, _ := c.abi.Pack("pause")
	from := crypto.PubkeyToAddress(c.key.PublicKey)
	if _, err := c.rpc.CallContract(ctx, ethereum.CallMsg{From: from, To: &c.vault, Data: data}, nil); err != nil {
		return common.Hash{}, fmt.Errorf("dry run: %w", err)
	}
	nonce, err := c.rpc.PendingNonceAt(ctx, from)
	if err != nil {
		return common.Hash{}, err
	}
	price, err := c.rpc.SuggestGasPrice(ctx)
	if err != nil {
		return common.Hash{}, err
	}
	// Pay double the suggested price so the pause lands ahead of a drain.
	price.Mul(price, big.NewInt(2))
	tx, err := types.SignTx(types.NewTx(&types.LegacyTx{Nonce: nonce, To: &c.vault, Gas: pauseGasLimit, GasPrice: price, Data: data}),
		types.NewEIP155Signer(c.chainID), c.key)
	if err != nil {
		return common.Hash{}, err
	}
	if err := c.rpc.SendTransaction(ctx, tx); err != nil {
		return common.Hash{}, err
	}
	for range 60 {
		if r, err := c.rpc.TransactionReceipt(ctx, tx.Hash()); err == nil {
			if r.Status != types.ReceiptStatusSuccessful {
				return tx.Hash(), fmt.Errorf("pause tx %s reverted", tx.Hash().Hex())
			}
			return tx.Hash(), nil
		}
		select {
		case <-ctx.Done():
			return tx.Hash(), ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return tx.Hash(), fmt.Errorf("pause tx %s not mined after 2m", tx.Hash().Hex())
}

func (c *ethChain) call(ctx context.Context, to common.Address, out any, method string, args ...any) error {
	data, err := c.abi.Pack(method, args...)
	if err != nil {
		return err
	}
	raw, err := c.rpc.CallContract(ctx, ethereum.CallMsg{To: &to, Data: data}, nil)
	if err != nil {
		return err
	}
	return c.abi.UnpackIntoInterface(out, method, raw)
}

// ledgerSource is one paying service and the bearer token it issued, "" for none.
type ledgerSource struct {
	url, token string
}

// httpLedger merges {"payouts":[...]} from every paying service.
type httpLedger struct {
	sources []ledgerSource
	client  *http.Client
}

// newHTTPLedger pairs the comma-separated urls with tokens by position. simToken fills an empty entry of broker-sim only.
func newHTTPLedger(urls, tokens, simToken string) (*httpLedger, error) {
	us := strings.Split(urls, ",")
	ts := make([]string, len(us))
	if strings.TrimSpace(tokens) != "" {
		if ts = strings.Split(tokens, ","); len(ts) != len(us) {
			return nil, fmt.Errorf("WATCHDOG_LEDGER_TOKENS has %d entries but WATCHDOG_LEDGER_URLS has %d", len(ts), len(us))
		}
	}
	l := &httpLedger{client: &http.Client{
		Timeout: 15 * time.Second,
		// net/http repeats the token to another port of the same host; a redirect is an error instead.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	for i, raw := range us {
		src := ledgerSource{url: strings.TrimSpace(raw), token: strings.TrimSpace(ts[i])}
		if src.url == "" {
			if src.token != "" {
				return nil, fmt.Errorf("WATCHDOG_LEDGER_TOKENS entry %d has no url", i+1)
			}
			continue
		}
		if src.token == "" && isSimLedger(src.url) {
			src.token = simToken
		}
		l.sources = append(l.sources, src)
	}
	return l, nil
}

// isSimLedger recognises broker-sim, which only listens on this machine; other services here must not get its operator token.
func isSimLedger(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return (host == "127.0.0.1" || host == "localhost" || host == "::1") && u.Path == "/sim/payouts"
}

func (l *httpLedger) Payouts(ctx context.Context) (map[common.Hash]LedgerPayout, error) {
	out := map[common.Hash]LedgerPayout{}
	for _, src := range l.sources {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.url, nil)
		if err != nil {
			return nil, err
		}
		if src.token != "" {
			req.Header.Set("Authorization", "Bearer "+src.token)
		}
		resp, err := l.client.Do(req)
		if err != nil {
			return nil, err
		}
		var body struct {
			Payouts []LedgerPayout `json:"payouts"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s: HTTP %d", src.url, resp.StatusCode)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", src.url, err)
		}
		for _, p := range body.Payouts {
			out[common.HexToHash(p.PayoutID)] = p
		}
	}
	return out, nil
}

var urlInText = regexp.MustCompile(`(\w+://)(?:[^\s"/@]*@)?([^\s"/?#]+)[^\s"]*`)

// describe is the text of err for logs and alerts. net/http puts the whole URL in its errors, and an RPC URL often holds
// an API key, so only the scheme and host of every URL stay.
func describe(err error) string { return urlInText.ReplaceAllString(err.Error(), "$1$2") }

// alerter logs every alert and also sends it to Telegram when configured.
type alerter struct {
	token, chat, thread string
	client              *http.Client
}

func newAlerter(token, chat, thread string) *alerter {
	return &alerter{token: token, chat: chat, thread: thread, client: &http.Client{Timeout: 10 * time.Second}}
}

func (a *alerter) Alert(ctx context.Context, msg string) {
	log.Printf("ALERT %s", msg)
	if a.token == "" || a.chat == "" {
		return
	}
	payload := map[string]any{"chat_id": a.chat, "text": msg, "disable_web_page_preview": true}
	if a.thread != "" {
		payload["message_thread_id"] = a.thread
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+a.token+"/sendMessage", bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		// The URL holds the bot token, so log only that the send failed.
		log.Print("vault-watchdog: telegram send failed")
		return
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("vault-watchdog: telegram HTTP %d", resp.StatusCode)
	}
}
