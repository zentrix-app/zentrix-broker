package main

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/shopspring/decimal"
)

// bscMainnet is refused: the simulator only ever pays test tokens.
const bscMainnet = 56

// payoutGasLimit matches payout-svc's vault gas limit.
const payoutGasLimit = 300_000

// vaultABI is the part of ZentrixRebateVault and its token the simulator uses.
const vaultABI = `[
 {"type":"function","name":"allocateAndClaim","stateMutability":"nonpayable","inputs":[{"name":"payoutId","type":"bytes32"},{"name":"recipient","type":"address"},{"name":"grossAmount","type":"uint256"},{"name":"netAmount","type":"uint256"},{"name":"relayerFee","type":"uint256"},{"name":"devFee","type":"uint256"},{"name":"deadline","type":"uint256"}],"outputs":[]},
 {"type":"function","name":"availableToAllocate","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
 {"type":"function","name":"remainingDailyLimit","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
 {"type":"function","name":"maxPayoutAmount","stateMutability":"view","inputs":[],"outputs":[{"type":"uint128"}]},
 {"type":"function","name":"requiredRelayerFee","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
 {"type":"function","name":"requiredDevFee","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
 {"type":"function","name":"paused","stateMutability":"view","inputs":[],"outputs":[{"type":"bool"}]},
 {"type":"function","name":"token","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"type":"function","name":"isPaid","stateMutability":"view","inputs":[{"name":"payoutId","type":"bytes32"}],"outputs":[{"type":"bool"}]},
 {"type":"function","name":"hasRole","stateMutability":"view","inputs":[{"name":"role","type":"bytes32"},{"name":"account","type":"address"}],"outputs":[{"type":"bool"}]},
 {"type":"function","name":"decimals","stateMutability":"view","inputs":[],"outputs":[{"type":"uint8"}]},
 {"type":"function","name":"balanceOf","stateMutability":"view","inputs":[{"name":"account","type":"address"}],"outputs":[{"type":"uint256"}]},
 {"type":"error","name":"Unauthorized","inputs":[{"name":"role","type":"bytes32"},{"name":"account","type":"address"}]},
 {"type":"error","name":"InvalidAddress","inputs":[{"name":"account","type":"address"}]},
 {"type":"error","name":"ZeroAmount","inputs":[]},
 {"type":"error","name":"Paused","inputs":[]},
 {"type":"error","name":"DeadlineExpired","inputs":[{"name":"deadline","type":"uint256"}]},
 {"type":"error","name":"InvalidAmountSplit","inputs":[{"name":"grossAmount","type":"uint256"},{"name":"splitTotal","type":"uint256"}]},
 {"type":"error","name":"InvalidFee","inputs":[{"name":"relayerFee","type":"uint256"},{"name":"devFee","type":"uint256"}]},
 {"type":"error","name":"DuplicatePayout","inputs":[{"name":"payoutId","type":"bytes32"}]},
 {"type":"error","name":"PayoutAboveMax","inputs":[{"name":"grossAmount","type":"uint256"},{"name":"maxPayoutAmount","type":"uint256"}]},
 {"type":"error","name":"DailyLimitExceeded","inputs":[{"name":"remaining","type":"uint256"},{"name":"requested","type":"uint256"}]},
 {"type":"error","name":"InsufficientFunds","inputs":[{"name":"available","type":"uint256"},{"name":"required","type":"uint256"}]},
 {"type":"error","name":"UnsupportedTokenTransfer","inputs":[{"name":"expected","type":"uint256"},{"name":"actual","type":"uint256"}]}
]`

// VaultConfig is read from SIM_PAYOUT_* env; the feature is off unless all three are set.
type VaultConfig struct {
	RPCURL     string
	Vault      string
	PrivateKey string
	Explorer   string
}

// VaultInfo is what the UI shows about the vault before paying.
type VaultInfo struct {
	Enabled        bool            `json:"enabled"`
	ChainID        int64           `json:"chain_id,omitempty"`
	Vault          string          `json:"vault,omitempty"`
	Token          string          `json:"token,omitempty"`
	Relayer        string          `json:"relayer,omitempty"`
	Explorer       string          `json:"explorer,omitempty"`
	Fee            decimal.Decimal `json:"fee"`
	MaxPayout      decimal.Decimal `json:"max_payout"`
	Available      decimal.Decimal `json:"available"`
	RemainingDaily decimal.Decimal `json:"remaining_daily"`
	RelayerGas     decimal.Decimal `json:"relayer_gas"` // native coin (tBNB) left for gas
	Paused         bool            `json:"paused"`
	Error          string          `json:"error,omitempty"`
}

// vaultClient signs allocateAndClaim with the relayer key, like payout-svc does.
type vaultClient struct {
	rpc      *ethclient.Client
	abi      abi.ABI
	chainID  *big.Int
	key      *ecdsa.PrivateKey
	from     common.Address
	vault    common.Address
	token    common.Address
	decimals int32
	fee      decimal.Decimal
	feeUnits [2]*big.Int // relayer, dev
	explorer string
	mu       sync.Mutex // one signer: nonces must not interleave
}

func newVaultClient(ctx context.Context, cfg VaultConfig) (*vaultClient, error) {
	parsed, err := abi.JSON(strings.NewReader(vaultABI))
	if err != nil {
		return nil, err
	}
	if !common.IsHexAddress(cfg.Vault) {
		return nil, fmt.Errorf("SIM_PAYOUT_VAULT %q is not an address", cfg.Vault)
	}
	key, err := crypto.HexToECDSA(strings.TrimPrefix(cfg.PrivateKey, "0x"))
	if err != nil {
		return nil, errors.New("SIM_PAYOUT_PRIVATE_KEY is not a valid private key")
	}
	rpc, err := ethclient.DialContext(ctx, cfg.RPCURL)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", cfg.RPCURL, err)
	}
	c := &vaultClient{rpc: rpc, abi: parsed, key: key, from: crypto.PubkeyToAddress(key.PublicKey),
		vault: common.HexToAddress(cfg.Vault), explorer: strings.TrimRight(cfg.Explorer, "/")}
	if c.chainID, err = rpc.ChainID(ctx); err != nil {
		return nil, fmt.Errorf("chain id: %w", err)
	}
	if c.chainID.Int64() == bscMainnet {
		return nil, errors.New("SIM_PAYOUT_RPC_URL points at BSC mainnet; the simulator only pays on a testnet")
	}
	var tokenAddr common.Address
	if err := c.call(ctx, c.vault, &tokenAddr, "token"); err != nil {
		return nil, fmt.Errorf("vault %s: %w", c.vault.Hex(), err)
	}
	c.token = tokenAddr
	var dec uint8
	if err := c.call(ctx, c.token, &dec, "decimals"); err != nil {
		return nil, fmt.Errorf("token decimals: %w", err)
	}
	c.decimals = int32(dec)
	relayerFee, devFee := new(big.Int), new(big.Int)
	if err := c.call(ctx, c.vault, &relayerFee, "requiredRelayerFee"); err != nil {
		return nil, err
	}
	if err := c.call(ctx, c.vault, &devFee, "requiredDevFee"); err != nil {
		return nil, err
	}
	c.feeUnits = [2]*big.Int{relayerFee, devFee}
	c.fee = c.toDecimal(new(big.Int).Add(relayerFee, devFee))
	role := crypto.Keccak256Hash([]byte("RELAYER_ROLE"))
	var isRelayer bool
	if err := c.call(ctx, c.vault, &isRelayer, "hasRole", role, c.from); err != nil {
		return nil, err
	}
	if !isRelayer {
		return nil, fmt.Errorf("%s has no RELAYER_ROLE on vault %s", c.from.Hex(), c.vault.Hex())
	}
	return c, nil
}

func (c *vaultClient) Info(ctx context.Context) VaultInfo {
	info := VaultInfo{Enabled: true, ChainID: c.chainID.Int64(), Vault: c.vault.Hex(), Token: c.token.Hex(),
		Relayer: c.from.Hex(), Explorer: c.explorer, Fee: c.fee}
	maxPayout, available, daily := new(big.Int), new(big.Int), new(big.Int)
	err := errors.Join(
		c.call(ctx, c.vault, &maxPayout, "maxPayoutAmount"),
		c.call(ctx, c.vault, &available, "availableToAllocate"),
		c.call(ctx, c.vault, &daily, "remainingDailyLimit"),
		c.call(ctx, c.vault, &info.Paused, "paused"),
	)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	info.MaxPayout, info.Available, info.RemainingDaily = c.toDecimal(maxPayout), c.toDecimal(available), c.toDecimal(daily)
	if wei, err := c.rpc.BalanceAt(ctx, c.from, nil); err == nil {
		info.RelayerGas = decimal.NewFromBigInt(wei, -18)
	}
	return info
}

// Pay broadcasts allocateAndClaim after a dry run, so a revert is reported without spending gas.
func (c *vaultClient) Pay(ctx context.Context, payoutID common.Hash, to common.Address, gross decimal.Decimal, deadline time.Time) (common.Hash, error) {
	grossUnits := c.toUnits(gross)
	net := new(big.Int).Sub(grossUnits, c.feeUnits[0])
	net.Sub(net, c.feeUnits[1])
	if net.Sign() <= 0 {
		return common.Hash{}, fmt.Errorf("amount %s does not cover the %s fee", gross, c.fee)
	}
	data, err := c.abi.Pack("allocateAndClaim", payoutID, to, grossUnits, net, c.feeUnits[0], c.feeUnits[1], big.NewInt(deadline.Unix()))
	if err != nil {
		return common.Hash{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.rpc.CallContract(ctx, ethereum.CallMsg{From: c.from, To: &c.vault, Data: data}, nil); err != nil {
		return common.Hash{}, c.revertReason(err)
	}
	nonce, err := c.rpc.PendingNonceAt(ctx, c.from)
	if err != nil {
		return common.Hash{}, fmt.Errorf("nonce: %w", err)
	}
	gasPrice, err := c.rpc.SuggestGasPrice(ctx)
	if err != nil {
		return common.Hash{}, fmt.Errorf("gas price: %w", err)
	}
	tx, err := types.SignTx(types.NewTx(&types.LegacyTx{Nonce: nonce, To: &c.vault, Gas: payoutGasLimit, GasPrice: gasPrice, Data: data}),
		types.NewEIP155Signer(c.chainID), c.key)
	if err != nil {
		return common.Hash{}, err
	}
	if err := c.rpc.SendTransaction(ctx, tx); err != nil {
		return common.Hash{}, fmt.Errorf("broadcast: %w", err)
	}
	return tx.Hash(), nil
}

// Receipt reports whether hash was mined and succeeded.
func (c *vaultClient) Receipt(ctx context.Context, hash common.Hash) (found, ok bool, block int64, err error) {
	r, err := c.rpc.TransactionReceipt(ctx, hash)
	if errors.Is(err, ethereum.NotFound) {
		return false, false, 0, nil
	}
	if err != nil {
		return false, false, 0, err
	}
	return true, r.Status == types.ReceiptStatusSuccessful, r.BlockNumber.Int64(), nil
}

func (c *vaultClient) IsPaid(ctx context.Context, payoutID common.Hash) (bool, error) {
	var paid bool
	err := c.call(ctx, c.vault, &paid, "isPaid", payoutID)
	return paid, err
}

func (c *vaultClient) call(ctx context.Context, to common.Address, out any, method string, args ...any) error {
	data, err := c.abi.Pack(method, args...)
	if err != nil {
		return err
	}
	raw, err := c.rpc.CallContract(ctx, ethereum.CallMsg{To: &to, Data: data}, nil)
	if err != nil {
		return c.revertReason(err)
	}
	return c.abi.UnpackIntoInterface(out, method, raw)
}

// revertReason names the vault's custom error, e.g. "DailyLimitExceeded(4990, 5000)".
func (c *vaultClient) revertReason(err error) error {
	var de interface{ ErrorData() interface{} }
	if !errors.As(err, &de) {
		return err
	}
	s, _ := de.ErrorData().(string)
	raw, decErr := hexutil.Decode(s)
	if decErr != nil || len(raw) < 4 {
		return err
	}
	for name, e := range c.abi.Errors {
		if !bytesEqual(e.ID[:4], raw[:4]) {
			continue
		}
		vals, uerr := e.Inputs.Unpack(raw[4:])
		if uerr != nil {
			return fmt.Errorf("vault reverted: %s", name)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			if n, ok := v.(*big.Int); ok && name != "DeadlineExpired" {
				parts[i] = c.toDecimal(n).String()
				continue
			}
			parts[i] = fmt.Sprint(v)
		}
		return fmt.Errorf("vault reverted: %s(%s)", name, strings.Join(parts, ", "))
	}
	return err
}

func (c *vaultClient) toUnits(d decimal.Decimal) *big.Int {
	return d.Truncate(c.decimals).Shift(c.decimals).BigInt()
}

func (c *vaultClient) toDecimal(n *big.Int) decimal.Decimal {
	return decimal.NewFromBigInt(n, -c.decimals)
}

func bytesEqual(a, b []byte) bool {
	return string(a) == string(b)
}
