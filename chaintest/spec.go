package chaintest

import (
	"fmt"

	"github.com/IT-Kamianets/blockchain-chain/spec"
	"github.com/IT-Kamianets/blockchain-core/address"
	"github.com/IT-Kamianets/blockchain-core/coin"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// specInfo is the part of a resolved chain spec the tests use.
type specInfo struct {
	chainID  string
	prefix   string
	coin     coin.Metadata
	accounts []spec.ResolvedAccount
}

// loadSpec reads chain.yaml, resolves the local network and applies the
// address prefix to the SDK config.
func loadSpec(path string) (*specInfo, error) {
	s, err := spec.Load(path)
	if err != nil {
		return nil, err
	}
	r, err := s.Resolve(spec.LocalNetwork)
	if err != nil {
		return nil, err
	}
	if err := UsePrefix(r.Prefix); err != nil {
		return nil, err
	}
	return &specInfo{chainID: r.ChainID, prefix: r.Prefix, coin: r.Coin, accounts: r.Accounts}, nil
}

// UsePrefix sets the bech32 prefixes of the SDK config, which every
// sdk.AccAddress.String() call uses. The config is global, so all tests of one
// package must use the same prefix: a second, different prefix is an error.
func UsePrefix(prefix string) error {
	cfg := sdk.GetConfig()
	if cfg.GetBech32AccountAddrPrefix() == prefix {
		return nil
	}
	if usedPrefix != "" {
		return fmt.Errorf("the tests of this package already use the prefix %q, not %q: use one chain spec per package", usedPrefix, prefix)
	}
	if err := address.Prefix(prefix).Apply(cfg); err != nil {
		return err
	}
	usedPrefix = prefix
	return nil
}

var usedPrefix string

// applySpec stores the native coin metadata and funds the local accounts.
func (a *App) applySpec(s *specInfo) error {
	a.BankKeeper.SetDenomMetaData(a.ctx, s.coin.Bank())
	for _, acc := range s.accounts {
		addr := a.Account(acc.Name)
		if acc.Address != "" {
			bz, err := a.AddressCodec.StringToBytes(acc.Address)
			if err != nil {
				return fmt.Errorf("account %s: %w", acc.Name, err)
			}
			addr = sdk.AccAddress(bz)
			a.accounts[acc.Name] = addr
		}
		if acc.Balance.IsPositive() {
			a.Fund(addr, sdk.NewCoins(sdk.NewCoin(s.coin.Base, acc.Balance)))
		}
	}
	return nil
}
