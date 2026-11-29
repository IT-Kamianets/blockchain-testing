package chaintest

import (
	"encoding/json"
	"fmt"
	"testing"

	appv1alpha1 "cosmossdk.io/api/cosmos/app/v1alpha1"
	authmodulev1 "cosmossdk.io/api/cosmos/auth/module/v1"
	"cosmossdk.io/core/appconfig"
	"cosmossdk.io/depinject"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/runtime"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	pruningtypes "github.com/cosmos/cosmos-sdk/store/v2/pruning/types"
	"github.com/cosmos/cosmos-sdk/testutil/configurator"
	"github.com/cosmos/cosmos-sdk/testutil/network"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/cosmos/gogoproto/proto"
)

// ExtraModule is a module added to the app config of AppConfig.
type ExtraModule struct {
	// Name is the module name. The module comes after the standard modules
	// in genesis, begin block and end block order.
	Name string
	// Config is the module's app config message, such as &tokentypes.Module{}.
	Config proto.Message
	// Permissions of its module account, if it has one.
	Permissions []string
}

// AppConfigOptions describe a minimal chain for in-process networks.
type AppConfigOptions struct {
	// Prefix is the account address prefix. Default "cosmos".
	Prefix string
	// Modules are added to the standard ones: auth, bank, staking, tx,
	// consensus and genutil.
	Modules []ExtraModule
}

// AppConfig returns a depinject app config with the standard modules a
// network needs and the extra modules under test. Chains that have their own
// app config (app.AppConfig() in an Ignite chain) pass that to Network
// instead.
func AppConfig(o AppConfigOptions) depinject.Config {
	prefix := o.Prefix
	if prefix == "" {
		prefix = "cosmos"
	}
	opts := []configurator.ModuleOption{
		configurator.AuthModule(),
		configurator.BankModule(),
		configurator.StakingModule(),
		configurator.TxModule(),
		configurator.ConsensusModule(),
		configurator.GenutilModule(),
	}
	opts = append(opts, func(cfg *configurator.Config) {
		perms := []*authmodulev1.ModuleAccountPermission{
			{Account: "fee_collector"},
			{Account: "mint", Permissions: []string{"minter"}},
			{Account: "bonded_tokens_pool", Permissions: []string{"burner", "staking"}},
			{Account: "not_bonded_tokens_pool", Permissions: []string{"burner", "staking"}},
			{Account: "key_rotation_fee_pool", Permissions: []string{"burner"}},
			{Account: "gov", Permissions: []string{"burner"}},
		}
		for _, m := range o.Modules {
			perms = append(perms, &authmodulev1.ModuleAccountPermission{Account: m.Name, Permissions: m.Permissions})
			cfg.ModuleConfigs[m.Name] = &appv1alpha1.ModuleConfig{Name: m.Name, Config: appconfig.WrapAny(m.Config)}
			cfg.InitGenesisOrder = append(cfg.InitGenesisOrder, m.Name)
			// The runtime requires every module with a begin or end blocker in
			// those orders; listing one without blockers does no harm.
			cfg.BeginBlockersOrder = append(cfg.BeginBlockersOrder, m.Name)
			cfg.EndBlockersOrder = append(cfg.EndBlockersOrder, m.Name)
		}
		cfg.ModuleConfigs["auth"] = &appv1alpha1.ModuleConfig{
			Name:   "auth",
			Config: appconfig.WrapAny(&authmodulev1.Module{Bech32Prefix: prefix, ModuleAccountPermissions: perms}),
		}
	})
	return configurator.NewAppConfig(opts...)
}

// NetworkOptions describe an in-process network.
type NetworkOptions struct {
	// AppConfig is the app config of the chain: AppConfig(...) or the
	// chain's own app.AppConfig().
	AppConfig depinject.Config
	// Validators is the number of validators. Default 1.
	Validators int
	// Spec is the path of a chain.yaml: its chain ID, prefix and native coin
	// (as bond denom, fee denom and bank metadata) are used.
	Spec string
	// Accounts are funded at genesis with keys derived from their names, so
	// a TxClient signs for them. Accounts of the spec without an address are
	// funded the same way.
	Accounts []NetworkAccount
	// MinGasPrices are the minimum gas prices of every validator, such as
	// "0.01udemo". Default "0" of the native coin with a spec, otherwise the
	// SDK default. Transactions with a lower fee fail in CheckTx.
	MinGasPrices string
	// Configure changes the network config before the network starts, for
	// example module genesis states.
	Configure func(*network.Config)
}

// Network starts an in-process network: real CometBFT nodes with RPC, REST and
// gRPC, in the test process. It is cleaned up when the test ends.
func Network(t testing.TB, o NetworkOptions) *network.Network {
	t.Helper()
	cfg, err := NetworkConfig(o)
	if err != nil {
		t.Fatalf("chaintest: %v", err)
	}
	n, err := network.New(t, t.TempDir(), cfg)
	if err != nil {
		t.Fatalf("chaintest: start network: %v", err)
	}
	t.Cleanup(n.Cleanup)
	if _, err := n.WaitForHeight(1); err != nil {
		t.Fatalf("chaintest: network made no block: %v", err)
	}
	return n
}

// NetworkConfig builds the config Network uses, for tests that start the
// network themselves.
func NetworkConfig(o NetworkOptions) (network.Config, error) {
	if o.AppConfig == nil {
		o.AppConfig = AppConfig(AppConfigOptions{})
	}
	cfg, err := network.DefaultConfigWithAppConfig(o.AppConfig)
	if err != nil {
		return cfg, fmt.Errorf("network config: %w", err)
	}
	if o.Validators > 0 {
		cfg.NumValidators = o.Validators
	} else {
		cfg.NumValidators = 1
	}
	accounts := o.Accounts
	if o.Spec != "" {
		s, err := loadSpec(o.Spec)
		if err != nil {
			return cfg, err
		}
		if err := applySpecToNetwork(&cfg, s); err != nil {
			return cfg, err
		}
		var fromSpec []NetworkAccount
		for _, acc := range s.accounts {
			if acc.Address == "" && acc.Balance.IsPositive() {
				fromSpec = append(fromSpec, NetworkAccount{Name: acc.Name, Coins: sdk.NewCoins(sdk.NewCoin(s.coin.Base, acc.Balance))})
			}
		}
		accounts = append(fromSpec, accounts...)
	}
	if err := fundNetworkAccounts(&cfg, accounts); err != nil {
		return cfg, err
	}
	if o.MinGasPrices != "" {
		if _, err := sdk.ParseDecCoins(o.MinGasPrices); err != nil {
			return cfg, fmt.Errorf("min gas prices: %w", err)
		}
		cfg.MinGasPrices = o.MinGasPrices
	}
	if o.Configure != nil {
		o.Configure(&cfg)
	}
	// The SDK's constructor captured the chain ID when the config was made;
	// this one uses the chain ID the config ends up with.
	cfg.AppConstructor = appConstructor(o.AppConfig, cfg.ChainID)
	return cfg, nil
}

// appConstructor builds one app per validator from the app config, like the
// SDK's DefaultConfigWithAppConfig, with the given chain ID.
func appConstructor(appConfig depinject.Config, chainID string) network.AppConstructor {
	return func(val network.ValidatorI) servertypes.Application {
		var builder *runtime.AppBuilder
		if err := depinject.Inject(depinject.Configs(appConfig, depinject.Supply(val.GetCtx().Logger)), &builder); err != nil {
			panic(err)
		}
		app := builder.Build(
			dbm.NewMemDB(),
			baseapp.SetPruning(pruningtypes.NewPruningOptionsFromString(val.GetAppConfig().Pruning)),
			baseapp.SetMinGasPrices(val.GetAppConfig().MinGasPrices),
			baseapp.SetChainID(chainID),
		)
		if err := app.Load(true); err != nil {
			panic(err)
		}
		return app
	}
}

func applySpecToNetwork(cfg *network.Config, s *specInfo) error {
	cfg.ChainID = s.chainID
	cfg.BondDenom = s.coin.Base
	cfg.MinGasPrices = "0" + s.coin.Base

	var bank banktypes.GenesisState
	if bz, ok := cfg.GenesisState[banktypes.ModuleName]; ok {
		if err := cfg.Codec.UnmarshalJSON(bz, &bank); err != nil {
			return fmt.Errorf("bank genesis: %w", err)
		}
	}
	bank.DenomMetadata = append(bank.DenomMetadata, s.coin.Bank())
	bz, err := cfg.Codec.MarshalJSON(&bank)
	if err != nil {
		return err
	}
	cfg.GenesisState[banktypes.ModuleName] = json.RawMessage(bz)

	// The network does not copy BondDenom into the staking params, and since
	// Cosmos SDK v0.55 the key rotation fee must be paid in the bond denom.
	if raw, ok := cfg.GenesisState[stakingtypes.ModuleName]; ok {
		var staking stakingtypes.GenesisState
		if err := cfg.Codec.UnmarshalJSON(raw, &staking); err != nil {
			return fmt.Errorf("staking genesis: %w", err)
		}
		staking.Params.BondDenom = s.coin.Base
		staking.Params.KeyRotationFee.Denom = s.coin.Base
		bz, err := cfg.Codec.MarshalJSON(&staking)
		if err != nil {
			return err
		}
		cfg.GenesisState[stakingtypes.ModuleName] = json.RawMessage(bz)
	}
	return nil
}
