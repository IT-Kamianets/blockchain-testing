# blockchain-testing

Testing for modules and chains of the
[IT Kamianets Chain Framework](https://chain.itkamianets.com). It puts together
what the Cosmos SDK ships for testing (the integration test framework and
`testutil/network`) with the framework's chain spec and conventions:

| Level | Helper | What it gives you |
|---|---|---|
| Application | `chaintest.NewApp` | An in-memory app with the **real** auth and bank keepers and your modules: deliver messages, read events, query, fund accounts. |
| Genesis | `chaintest.GenesisRoundTrip` | Export, validate, import into a fresh app, export again and compare. |
| Upgrade | `chaintest.RehearseUpgrade` | Runs a `blockchain-core` upgrade registry through the real x/upgrade keeper. |
| Network | `chaintest.Network` | Real CometBFT validators in the test process, with RPC, REST and gRPC. |
| Transactions | `chaintest.TxClient` | Signed transactions with fees and gas on a network: funded test accounts, direct and Amino JSON signing, wait for the block, SDK errors. |
| Local network | `localnet/` | N validators of a chain binary in Docker, genesis built from their gentxs (not yet run, see below). |

```
go get github.com/IT-Kamianets/blockchain-testing
```

Built on Cosmos SDK v0.55, [blockchain-core](https://github.com/IT-Kamianets/blockchain-core)
and [blockchain-chain](https://github.com/IT-Kamianets/blockchain-chain) v0.2.0.
Test binaries need the replace block from the
[blockchain-core README](https://github.com/IT-Kamianets/blockchain-core#the-replace-block).

## An app for one test

```go
func newApp(t testing.TB) (*chaintest.App, keeper.Keeper) {
	var k keeper.Keeper
	app := chaintest.NewApp(t, chaintest.Options{
		Spec:           "testdata/chain.yaml", // prefix, native coin, funded accounts
		StoreKeys:      []string{types.StoreKey},
		ModuleAccounts: map[string][]string{types.ModuleName: {authtypes.Minter, authtypes.Burner}},
		Codecs:         []module.AppModuleBasic{token.AppModule{}},
		Modules: func(a *chaintest.App) map[string]appmodule.AppModule {
			k = keeper.NewKeeper(a.StoreService(types.StoreKey), a.Codec, a.AddressCodec, a.AuthorityBytes(), a.BankKeeper)
			return map[string]appmodule.AppModule{types.ModuleName: token.NewAppModule(a.Codec, k, a.AccountKeeper, a.BankKeeper)}
		},
	})
	return app, k
}

func TestMintRespectsCap(t *testing.T) {
	app, _ := newApp(t)
	alice := app.Account("alice") // funded by the spec

	res := app.MustDeliver(&types.MsgCreateDenom{Creator: app.Address(alice), Subdenom: "points", MaxSupply: math.NewInt(100)})
	var created types.MsgCreateDenomResponse
	app.Unpack(res, &created)

	_, err := app.Deliver(&types.MsgMint{Admin: app.Address(alice), Amount: sdk.NewInt64Coin(created.Denom, 101)})
	if !types.IsErr(err, types.ErrSupplyCap) {
		t.Fatal(err)
	}
}
```

`App` gives you:

| | |
|---|---|
| `Account(name)` | A stable address for a name; spec accounts come back funded, with their spec address when they have one. |
| `Address(addr)` | The bech32 string with the app's prefix. |
| `Fund(addr, coins)`, `Balance(addr, denom)` | Mint coins to an address through the bank module, read a balance. |
| `Deliver(msg)`, `MustDeliver(msg)` | Run a message through the message router, without signatures or fees. A failing message changes nothing. Returns the response and the events; `Result.Attribute(type, key)` reads one. |
| `Unpack(result, &resp)` | Unmarshal the response. |
| `QueryConn()` | A gRPC connection for the generated `NewQueryClient` of any module. |
| `NextBlock()` | Next height and time, with begin and end blockers. |
| `Ctx()`, `Context()`, `Modules()`, `Configurator()` | The current block context, the module manager and a configurator for migrations. |
| `AccountKeeper`, `BankKeeper`, `UpgradeKeeper`, `Codec`, `AddressCodec`, `Authority`, `NativeDenom` | The real keepers and settings, to build your keepers in `Options.Modules`. |

Without `Spec`, the app uses the prefix already configured in the SDK and the
denom `stake`.

### The address prefix

The Cosmos SDK keeps the bech32 prefix in a global config that every
`AccAddress.String()` uses, so all tests of one package use one prefix. Set it
once:

```go
func TestMain(m *testing.M) {
	if err := chaintest.UsePrefix("demo"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
```

A spec with another prefix in the same package is reported as an error.

## Genesis

```go
build := func(t testing.TB) *chaintest.App { app, _ := newApp(t); return app }
chaintest.GenesisRoundTrip(t, build, func(app *chaintest.App) {
	// put state into the first app: denoms, balances, records
})
```

Every module's exported genesis must pass its `ValidateGenesis`, and a second
app initialised from it must export the same JSON.

## Upgrades

Build the app with `Options{Upgrade: true}`, then:

```go
chaintest.RehearseUpgrade(t, app, chaintest.UpgradeRehearsal{
	Registry:     registry,                         // the chain's blockchain-core upgrade.Registry
	Name:         "v1.1.0",
	FromVersions: module.VersionMap{"token": 1},    // run token's migrations from version 1
	Before:       func(a *chaintest.App) { /* old state */ },
	After:        func(a *chaintest.App) { /* check the migrated state */ },
})
```

It schedules the plan, moves to the upgrade height, applies it with the x/upgrade
keeper and checks that x/upgrade records it as done.

## Networks

```go
n := chaintest.Network(t, chaintest.NetworkOptions{
	AppConfig: chaintest.AppConfig(chaintest.AppConfigOptions{
		Prefix:  "demo",
		Modules: []chaintest.ExtraModule{{Name: "token", Config: &tokentypes.Module{}, Permissions: []string{"minter", "burner"}}},
	}),
	Validators: 2,
	Spec:       "testdata/chain.yaml",
})
q := tokentypes.NewQueryClient(n.Validators[0].ClientCtx)
```

`AppConfig` is a minimal chain (auth, bank, staking, tx, consensus, genutil)
plus your modules, wired by depinject. A chain scaffolded by Ignite passes its own
`app.AppConfig()` instead. With a spec, the network uses its chain ID and its
native coin as bond denom, fee denom and bank metadata, and sets the staking
key rotation fee to the same denom, which Cosmos SDK v0.55 requires.

`NetworkOptions` also takes:

| Field | |
|---|---|
| `Accounts` | `[]NetworkAccount{{Name, Coins}}` funded at genesis. Accounts of the spec without an address are funded too. |
| `MinGasPrices` | The minimum gas prices of every validator, such as `"0.01udemo"`. Default `0` of the native coin with a spec. |
| `Configure` | Change the network config before it starts, such as module genesis states. |

## Signed transactions with fees

`Network` runs the real ante handler, so a transaction there is signed, pays
its fee and is checked against the validators' minimum gas prices. `TxClient`
does all of that for test accounts:

```go
n := chaintest.Network(t, chaintest.NetworkOptions{
	AppConfig:    chaintest.AppConfig(chaintest.AppConfigOptions{Prefix: "demo"}),
	Spec:         "testdata/chain.yaml", // alice and bob are funded
	Accounts:     []chaintest.NetworkAccount{{Name: "carol", Coins: sdk.NewCoins(sdk.NewInt64Coin("udemo", 50_000))}},
	MinGasPrices: "0.01udemo",
})
c := chaintest.NewTxClient(t, n)
bob := c.Address("bob")

// a fixed fee and gas limit, signed with SIGN_MODE_DIRECT
res, err := c.Send("alice", bob, sdk.NewCoins(sdk.NewInt64Coin("udemo", 100)),
	chaintest.TxOptions{Fees: sdk.NewCoins(sdk.NewInt64Coin("udemo", 3000)), Gas: 200_000})

// simulated gas, fee from a gas price, signed the way Ledger and Amino wallets sign
price := sdk.NewDecCoins(sdk.NewDecCoinFromDec("udemo", math.LegacyMustNewDecFromStr("0.01")))
res, err = c.Broadcast("carol", chaintest.TxOptions{GasPrices: price, SignMode: signing.SignMode_SIGN_MODE_LEGACY_AMINO_JSON},
	&tokentypes.MsgCreateDenom{ /* any message */ })

// a fee below the minimum gas price fails in CheckTx
_, err = c.Send("alice", bob, coins, chaintest.TxOptions{Fees: sdk.NewCoins(sdk.NewInt64Coin("udemo", 1)), Gas: 200_000})
errors.Is(err, sdkerrors.ErrInsufficientFee) // true
```

| | |
|---|---|
| `AccountMnemonic(name)`, `AccountKey(name)`, `AccountAddress(name)` | The key of a test account comes from its name: the same in every test and on every machine. These keys are public; never use them on a real network. Network addresses differ from `App.Account` addresses (the in-memory app does not sign). |
| `NewTxClient(t, n)` | A client over the first validator's RPC and gRPC with an in-memory keyring (`Keyring`, `ClientCtx`). |
| `Address(name)` | Adds the key of a test account to the keyring and returns its address. |
| `Broadcast(from, opts, msgs...)`, `MustBroadcast` | Gets the account number and sequence, simulates gas when `Gas` is 0 (times `GasAdjustment`, default 1.5), sets the fee from `Fees` or `GasPrices`, signs, broadcasts and waits until the transaction is in a block (`Timeout`, default 30 s). Returns the `sdk.TxResponse`. |
| `Send(from, to, coins, opts)` | `Broadcast` of a bank `MsgSend`. |
| `Balance(addr, denom)` | A balance at the latest block. |
| `WaitForTx(hash)` | Waits for any transaction. |
| `TxOptions.Fee(gas)` | The fee the options pay for a gas limit. |

A transaction the chain rejects, in CheckTx or in the block, returns its
response and a `*chaintest.TxError` that `errors.Is` matches with the SDK
error of its code (`sdkerrors.ErrInsufficientFee`, `ErrInsufficientFunds`,
your module's errors).

The `AppConfig` chain has no distribution module, so fees stay in the
`fee_collector` module account, where a test can check them.

## Development

```
go vet ./...
go test -race -cover ./...        # includes a two-validator network
go test -short ./...              # skips the network
```

## License

MIT
