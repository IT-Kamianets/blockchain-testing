package chaintest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/client"
	clienttx "github.com/cosmos/cosmos-sdk/client/tx"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	"github.com/cosmos/cosmos-sdk/crypto/keyring"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/cosmos/cosmos-sdk/testutil/network"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authtx "github.com/cosmos/cosmos-sdk/x/auth/tx"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/go-bip39"
)

// NetworkAccount is an account funded in the genesis of an in-process
// network. Its key comes from its name (see AccountMnemonic), so a TxClient
// can sign for it.
type NetworkAccount struct {
	Name  string
	Coins sdk.Coins
}

// AccountMnemonic returns the mnemonic of a test account. It depends only on
// the name, so the same name has the same key in every test and on every
// machine. Test keys are public: never use them on a real network.
func AccountMnemonic(name string) string {
	entropy := sha256.Sum256([]byte("chaintest/key/" + name))
	m, err := bip39.NewMnemonic(entropy[:])
	if err != nil {
		panic(fmt.Sprintf("chaintest: mnemonic of %s: %v", name, err))
	}
	return m
}

// AccountKey returns the secp256k1 key of a test account, derived from
// AccountMnemonic on the standard path m/44'/118'/0'/0/0.
func AccountKey(name string) cryptotypes.PrivKey {
	bz, err := hd.Secp256k1.Derive()(AccountMnemonic(name), "", sdk.FullFundraiserPath)
	if err != nil {
		panic(fmt.Sprintf("chaintest: key of %s: %v", name, err))
	}
	return hd.Secp256k1.Generate()(bz)
}

// AccountAddress returns the address of a test account on networks. It is
// not the address App.Account gives for the same name: App does not sign.
func AccountAddress(name string) sdk.AccAddress {
	return sdk.AccAddress(AccountKey(name).PubKey().Address())
}

// fundNetworkAccounts adds the accounts and their balances to the auth and
// bank genesis of the network config.
func fundNetworkAccounts(cfg *network.Config, accounts []NetworkAccount) error {
	if len(accounts) == 0 {
		return nil
	}
	var auth authtypes.GenesisState
	if err := cfg.Codec.UnmarshalJSON(cfg.GenesisState[authtypes.ModuleName], &auth); err != nil {
		return fmt.Errorf("auth genesis: %w", err)
	}
	var bank banktypes.GenesisState
	if err := cfg.Codec.UnmarshalJSON(cfg.GenesisState[banktypes.ModuleName], &bank); err != nil {
		return fmt.Errorf("bank genesis: %w", err)
	}
	seen := map[string]bool{}
	var genAccounts []authtypes.GenesisAccount
	for _, acc := range accounts {
		if acc.Name == "" {
			return errors.New("network account without a name")
		}
		if seen[acc.Name] {
			return fmt.Errorf("network account %s is listed twice", acc.Name)
		}
		seen[acc.Name] = true
		addr := AccountAddress(acc.Name)
		genAccounts = append(genAccounts, authtypes.NewBaseAccount(addr, nil, 0, 0))
		if !acc.Coins.IsZero() {
			bank.Balances = append(bank.Balances, banktypes.Balance{Address: addr.String(), Coins: acc.Coins.Sort()})
		}
	}
	packed, err := authtypes.PackAccounts(genAccounts)
	if err != nil {
		return err
	}
	auth.Accounts = append(auth.Accounts, packed...)
	authJSON, err := cfg.Codec.MarshalJSON(&auth)
	if err != nil {
		return err
	}
	bankJSON, err := cfg.Codec.MarshalJSON(&bank)
	if err != nil {
		return err
	}
	cfg.GenesisState[authtypes.ModuleName] = authJSON
	cfg.GenesisState[banktypes.ModuleName] = bankJSON
	return nil
}

// TxClient builds, signs and broadcasts transactions on an in-process
// network, through the RPC and gRPC of its first validator, and waits until
// they are in a block. The keys of test accounts (AccountMnemonic) are in an
// in-memory keyring.
type TxClient struct {
	T       testing.TB
	Network *network.Network
	// Keyring holds the keys added by Address. Add other keys to it to sign
	// with them.
	Keyring keyring.Keyring
	// ClientCtx is the client context of the first validator with Keyring.
	ClientCtx client.Context
	// Timeout is how long Broadcast waits for a block with the transaction.
	// Default 30 seconds.
	Timeout time.Duration
}

// NewTxClient returns a TxClient for a network started by Network.
func NewTxClient(t testing.TB, n *network.Network) *TxClient {
	t.Helper()
	if len(n.Validators) == 0 {
		t.Fatal("chaintest: the network has no validators")
	}
	kr := keyring.NewInMemory(n.Config.Codec)
	return &TxClient{
		T:         t,
		Network:   n,
		Keyring:   kr,
		ClientCtx: n.Validators[0].ClientCtx.WithKeyring(kr),
		Timeout:   30 * time.Second,
	}
}

// Address adds the key of a test account to the keyring, if it is not there
// yet, and returns its address. Accounts of NetworkOptions.Accounts and of
// the chain spec are funded at genesis.
func (c *TxClient) Address(name string) sdk.AccAddress {
	c.T.Helper()
	if rec, err := c.Keyring.Key(name); err == nil {
		addr, err := rec.GetAddress()
		if err != nil {
			c.T.Fatalf("chaintest: %v", err)
		}
		return addr
	}
	rec, err := c.Keyring.NewAccount(name, AccountMnemonic(name), "", sdk.FullFundraiserPath, hd.Secp256k1)
	if err != nil {
		c.T.Fatalf("chaintest: add key %s: %v", name, err)
	}
	addr, err := rec.GetAddress()
	if err != nil {
		c.T.Fatalf("chaintest: %v", err)
	}
	return addr
}

// Balance returns the balance of an address in one denom, at the latest
// block.
func (c *TxClient) Balance(addr sdk.AccAddress, denom string) math.Int {
	c.T.Helper()
	res, err := banktypes.NewQueryClient(c.ClientCtx).Balance(context.Background(),
		&banktypes.QueryBalanceRequest{Address: addr.String(), Denom: denom})
	if err != nil {
		c.T.Fatalf("chaintest: balance of %s: %v", addr, err)
	}
	return res.Balance.Amount
}

// TxOptions are the fee, gas and signing settings of a transaction.
type TxOptions struct {
	// Fees is the fee the signer pays. Leave it empty when GasPrices is set.
	Fees sdk.Coins
	// GasPrices sets the fee to ceil(gas * price), the way the CLI flag
	// --gas-prices does.
	GasPrices sdk.DecCoins
	// Gas is the gas limit. Zero simulates the transaction and uses the gas
	// it needs times GasAdjustment.
	Gas uint64
	// GasAdjustment multiplies the simulated gas. Default 1.5.
	GasAdjustment float64
	// SignMode is SIGN_MODE_DIRECT by default; SIGN_MODE_LEGACY_AMINO_JSON
	// signs the way Ledger devices and Amino wallets do.
	SignMode signing.SignMode
	// Memo is the memo of the transaction.
	Memo string
}

// Fee returns the fee of options with Fees or GasPrices for a gas limit.
func (o TxOptions) Fee(gas uint64) sdk.Coins {
	if !o.GasPrices.IsZero() {
		limit := math.LegacyNewDec(int64(gas))
		fees := sdk.NewCoins()
		for _, p := range o.GasPrices {
			fees = fees.Add(sdk.NewCoin(p.Denom, p.Amount.Mul(limit).Ceil().RoundInt()))
		}
		return fees
	}
	return o.Fees
}

// Broadcast signs the messages with the key of a test account, broadcasts
// them in one transaction and waits until it is in a block. A transaction
// that fails in CheckTx (a fee below the minimum gas prices, a bad
// signature) or in the block returns the response and an error that
// errors.Is matches with the SDK error, such as sdkerrors.ErrInsufficientFee.
// Other errors (no network, a timeout) come back with a nil response.
func (c *TxClient) Broadcast(from string, o TxOptions, msgs ...sdk.Msg) (*sdk.TxResponse, error) {
	c.T.Helper()
	addr := c.Address(from)
	ctx := c.ClientCtx.WithFromAddress(addr).WithFromName(from)

	num, seq, err := ctx.AccountRetriever.GetAccountNumberSequence(ctx, addr)
	if err != nil {
		return nil, fmt.Errorf("chaintest: account %s (%s): %w", from, addr, err)
	}
	signMode := o.SignMode
	if signMode == signing.SignMode_SIGN_MODE_UNSPECIFIED {
		signMode = signing.SignMode_SIGN_MODE_DIRECT
	}
	adjustment := o.GasAdjustment
	if adjustment == 0 {
		adjustment = 1.5
	}
	txf := clienttx.Factory{}.
		WithTxConfig(ctx.TxConfig).
		WithAccountRetriever(ctx.AccountRetriever).
		WithKeybase(c.Keyring).
		WithFromName(from).
		WithChainID(ctx.ChainID).
		WithAccountNumber(num).
		WithSequence(seq).
		WithGasAdjustment(adjustment).
		WithSignMode(signMode).
		WithMemo(o.Memo)

	gas := o.Gas
	if gas == 0 {
		_, adjusted, err := clienttx.CalculateGas(ctx, txf, msgs...)
		if err != nil {
			return nil, fmt.Errorf("chaintest: simulate: %w", err)
		}
		gas = adjusted
	}
	txf = txf.WithGas(gas)
	if fees := o.Fee(gas); !fees.IsZero() {
		txf = txf.WithFees(fees.String())
	}

	builder, err := txf.BuildUnsignedTx(msgs...)
	if err != nil {
		return nil, fmt.Errorf("chaintest: build tx: %w", err)
	}
	if err := clienttx.Sign(context.Background(), txf, from, builder, true); err != nil {
		return nil, fmt.Errorf("chaintest: sign tx: %w", err)
	}
	bz, err := ctx.TxConfig.TxEncoder()(builder.GetTx())
	if err != nil {
		return nil, fmt.Errorf("chaintest: encode tx: %w", err)
	}

	res, err := ctx.BroadcastTxSync(bz)
	if err != nil {
		return nil, fmt.Errorf("chaintest: broadcast: %w", err)
	}
	if res.Code != 0 {
		return res, txError(res)
	}
	final, err := c.WaitForTx(res.TxHash)
	if err != nil {
		return nil, err
	}
	if final.Code != 0 {
		return final, txError(final)
	}
	return final, nil
}

// MustBroadcast is Broadcast that fails the test on any error.
func (c *TxClient) MustBroadcast(from string, o TxOptions, msgs ...sdk.Msg) *sdk.TxResponse {
	c.T.Helper()
	res, err := c.Broadcast(from, o, msgs...)
	if err != nil {
		c.T.Fatalf("chaintest: %v", err)
	}
	return res
}

// Send broadcasts a bank MsgSend from a test account.
func (c *TxClient) Send(from string, to sdk.AccAddress, amount sdk.Coins, o TxOptions) (*sdk.TxResponse, error) {
	c.T.Helper()
	msg := banktypes.NewMsgSend(c.Address(from), to, amount)
	return c.Broadcast(from, o, msg)
}

// WaitForTx waits until a transaction is in a block and returns its result.
func (c *TxClient) WaitForTx(hash string) (*sdk.TxResponse, error) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		res, err := authtx.QueryTx(c.ClientCtx, hash)
		if err == nil {
			return res, nil
		}
		if !strings.Contains(err.Error(), "not found") {
			return nil, fmt.Errorf("chaintest: query tx %s: %w", hash, err)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("chaintest: tx %s is not in a block after %s", hash, timeout)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TxError is the error of a transaction that the chain rejected.
type TxError struct {
	Response *sdk.TxResponse
	err      error
}

func txError(res *sdk.TxResponse) error {
	return &TxError{Response: res, err: errorsmod.ABCIError(res.Codespace, res.Code, res.RawLog)}
}

func (e *TxError) Error() string {
	return fmt.Sprintf("chaintest: tx %s failed with code %d (%s): %s", e.Response.TxHash, e.Response.Code, e.Response.Codespace, e.Response.RawLog)
}

// Unwrap returns the SDK error of the code, for errors.Is.
func (e *TxError) Unwrap() error { return e.err }
