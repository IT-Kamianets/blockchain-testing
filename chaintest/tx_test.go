package chaintest_test

import (
	"errors"
	"testing"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/IT-Kamianets/blockchain-testing/chaintest"
)

func TestAccountKeysAreStable(t *testing.T) {
	if chaintest.AccountMnemonic("alice") != chaintest.AccountMnemonic("alice") {
		t.Fatal("the mnemonic of a name changed")
	}
	if chaintest.AccountAddress("alice").Equals(chaintest.AccountAddress("bob")) {
		t.Fatal("two names have one address")
	}
	got := chaintest.AccountAddress("alice")
	want := sdk.AccAddress(chaintest.AccountKey("alice").PubKey().Address())
	if !got.Equals(want) {
		t.Fatalf("address %s, key address %s", got, want)
	}
}

func TestFeeOfGasPrices(t *testing.T) {
	o := chaintest.TxOptions{GasPrices: sdk.NewDecCoins(sdk.NewDecCoinFromDec("udemo", math.LegacyMustNewDecFromStr("0.015")))}
	if fee := o.Fee(100_001); !fee.Equal(sdk.NewCoins(sdk.NewInt64Coin("udemo", 1501))) {
		t.Fatalf("fee %s", fee)
	}
}

// TestSignedTransactionsWithFees runs signed bank transactions on a network
// whose validators require a minimum gas price.
func TestSignedTransactionsWithFees(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a network")
	}
	const denom = "udemo"
	n := chaintest.Network(t, chaintest.NetworkOptions{
		AppConfig:    chaintest.AppConfig(chaintest.AppConfigOptions{Prefix: "demo"}),
		Spec:         spec, // funds alice and bob
		Accounts:     []chaintest.NetworkAccount{{Name: "carol", Coins: sdk.NewCoins(sdk.NewInt64Coin(denom, 50_000))}},
		MinGasPrices: "0.01" + denom,
	})
	c := chaintest.NewTxClient(t, n)
	alice, bob, carol := c.Address("alice"), c.Address("bob"), c.Address("carol")
	feeCollector := authtypes.NewModuleAddress(authtypes.FeeCollectorName)

	if got := c.Balance(carol, denom); !got.Equal(math.NewInt(50_000)) {
		t.Fatalf("carol has %s at genesis", got)
	}
	if !c.Balance(alice, denom).IsPositive() || !c.Balance(bob, denom).IsPositive() {
		t.Fatal("the spec accounts are not funded on the network")
	}

	t.Run("direct sign mode pays the fee", func(t *testing.T) {
		aliceBefore, bobBefore, feesBefore := c.Balance(alice, denom), c.Balance(bob, denom), c.Balance(feeCollector, denom)
		fee := sdk.NewCoins(sdk.NewInt64Coin(denom, 3_000))
		res, err := c.Send("alice", bob, sdk.NewCoins(sdk.NewInt64Coin(denom, 100)), chaintest.TxOptions{Fees: fee, Gas: 200_000})
		if err != nil {
			t.Fatal(err)
		}
		if res.Height == 0 || res.GasUsed == 0 {
			t.Fatalf("tx result %+v", res)
		}
		if got, want := c.Balance(alice, denom), aliceBefore.SubRaw(100+3_000); !got.Equal(want) {
			t.Fatalf("alice has %s, want %s", got, want)
		}
		if got, want := c.Balance(bob, denom), bobBefore.AddRaw(100); !got.Equal(want) {
			t.Fatalf("bob has %s, want %s", got, want)
		}
		// The app has no distribution module, so the fee stays with the fee collector.
		if got, want := c.Balance(feeCollector, denom), feesBefore.AddRaw(3_000); !got.Equal(want) {
			t.Fatalf("fee collector has %s, want %s", got, want)
		}
	})

	t.Run("amino json sign mode with simulated gas", func(t *testing.T) {
		before := c.Balance(carol, denom)
		price := sdk.NewDecCoins(sdk.NewDecCoinFromDec(denom, math.LegacyMustNewDecFromStr("0.01")))
		o := chaintest.TxOptions{GasPrices: price, SignMode: signing.SignMode_SIGN_MODE_LEGACY_AMINO_JSON, Memo: "amino"}
		res, err := c.Send("carol", alice, sdk.NewCoins(sdk.NewInt64Coin(denom, 7)), o)
		if err != nil {
			t.Fatal(err)
		}
		fee := o.Fee(uint64(res.GasWanted))
		if got, want := c.Balance(carol, denom), before.SubRaw(7).Sub(fee.AmountOf(denom)); !got.Equal(want) {
			t.Fatalf("carol has %s, want %s (fee %s)", got, want, fee)
		}
	})

	t.Run("a fee below the minimum gas price is rejected", func(t *testing.T) {
		before := c.Balance(alice, denom)
		res, err := c.Send("alice", bob, sdk.NewCoins(sdk.NewInt64Coin(denom, 100)),
			chaintest.TxOptions{Fees: sdk.NewCoins(sdk.NewInt64Coin(denom, 1)), Gas: 200_000})
		if !errors.Is(err, sdkerrors.ErrInsufficientFee) {
			t.Fatalf("want an insufficient fee error, got %v", err)
		}
		var txErr *chaintest.TxError
		if !errors.As(err, &txErr) || res == nil || res.Code != sdkerrors.ErrInsufficientFee.ABCICode() {
			t.Fatalf("response %+v", res)
		}
		if err := n.WaitForNextBlock(); err != nil {
			t.Fatal(err)
		}
		if got := c.Balance(alice, denom); !got.Equal(before) {
			t.Fatalf("a rejected tx changed alice's balance: %s to %s", before, got)
		}
	})

	t.Run("a fee above the balance is rejected", func(t *testing.T) {
		_, err := c.Send("carol", bob, sdk.NewCoins(sdk.NewInt64Coin(denom, 1)),
			chaintest.TxOptions{Fees: sdk.NewCoins(sdk.NewInt64Coin(denom, 10_000_000)), Gas: 200_000})
		if !errors.Is(err, sdkerrors.ErrInsufficientFunds) {
			t.Fatalf("want an insufficient funds error, got %v", err)
		}
	})
}
