// Package chaintest tests modules and chains of the IT Kamianets Chain
// Framework. It puts together what the Cosmos SDK ships for testing (the
// integration test framework and testutil/network) with the framework's
// conventions and chain spec:
//
//   - NewApp: an in-memory app with real auth and bank keepers and the
//     modules under test, to deliver messages and read events.
//   - GenesisRoundTrip: export, validate and import the state of every module.
//   - RehearseUpgrade: run a blockchain-core upgrade registry through x/upgrade.
//   - AppConfig and Network: in-process networks of several validators.
package chaintest

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"cosmossdk.io/core/address"
	"cosmossdk.io/core/appmodule"
	coreheader "cosmossdk.io/core/header"
	corestore "cosmossdk.io/core/store"
	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/tmhash"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/codec"
	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil/integration"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	"github.com/cosmos/cosmos-sdk/x/auth"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authsims "github.com/cosmos/cosmos-sdk/x/auth/simulation"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/bank"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	"github.com/cosmos/cosmos-sdk/x/upgrade"
	upgradekeeper "github.com/cosmos/cosmos-sdk/x/upgrade/keeper"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
	"github.com/cosmos/gogoproto/grpc"
	gogogrpc "google.golang.org/grpc"
)

// GovModuleName is the governance module, the default authority of every
// module the framework builds.
const GovModuleName = "gov"

// Options describe the app of one test.
type Options struct {
	// Spec is the path of a chain.yaml. When set, its address prefix, native
	// coin and local accounts are applied: the coin metadata is stored in the
	// bank module and every account is funded. See ApplySpec.
	Spec string

	// StoreKeys are the store keys of the modules under test.
	StoreKeys []string

	// ModuleAccounts are the module accounts and their permissions, such as
	// {"token": {authtypes.Minter, authtypes.Burner}}.
	ModuleAccounts map[string][]string

	// Codecs are the modules whose types must be registered in the codec,
	// usually the zero value of each AppModule.
	Codecs []module.AppModuleBasic

	// Modules creates the modules under test once the stores, the codec and
	// the auth and bank keepers exist. Keepers are built inside it from the
	// fields of App.
	Modules func(app *App) map[string]appmodule.AppModule

	// Upgrade adds the x/upgrade keeper, needed by RehearseUpgrade.
	Upgrade bool

	// Logger replaces the default, which discards logs.
	Logger log.Logger
}

// App is an in-memory application for one test: the Cosmos SDK integration
// app with real auth and bank keepers and the modules under test.
type App struct {
	T testing.TB

	Codec        codec.Codec
	Registry     codectypes.InterfaceRegistry
	AddressCodec address.Codec
	// Authority is the governance module address, as a string.
	Authority string
	// NativeDenom is the base denom of the chain spec, or "stake".
	NativeDenom string

	AccountKeeper authkeeper.AccountKeeper
	BankKeeper    bankkeeper.BaseKeeper
	UpgradeKeeper *upgradekeeper.Keeper // nil unless Options.Upgrade

	keys      map[string]*storetypes.KVStoreKey
	modules   map[string]appmodule.AppModule
	manager   *module.Manager
	integ     *integration.App
	ctx       sdk.Context
	accounts  map[string]sdk.AccAddress
	initOrder []string
}

// NewApp builds the app. It fails the test on any setup error.
func NewApp(t testing.TB, opts Options) *App {
	t.Helper()

	var spec *specInfo
	if opts.Spec != "" {
		s, err := loadSpec(opts.Spec)
		if err != nil {
			t.Fatalf("chaintest: %v", err)
		}
		spec = s
	}

	prefix := sdk.GetConfig().GetBech32AccountAddrPrefix()
	if spec != nil {
		prefix = spec.prefix
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.NewNopLogger()
	}

	basics := []module.AppModuleBasic{auth.AppModule{}, bank.AppModule{}}
	if opts.Upgrade {
		basics = append(basics, upgrade.AppModule{})
	}
	enc := moduletestutil.MakeTestEncodingConfig(append(basics, opts.Codecs...)...)

	names := []string{authtypes.StoreKey, banktypes.StoreKey}
	if opts.Upgrade {
		names = append(names, upgradetypes.StoreKey)
	}
	names = append(names, opts.StoreKeys...)
	keys := storetypes.NewKVStoreKeys(names...)

	cms := integration.CreateMultiStore(keys, logger)
	ctx := sdk.NewContext(cms, cmtproto.Header{}, false, logger)

	app := &App{
		T:            t,
		Codec:        enc.Codec,
		Registry:     enc.InterfaceRegistry,
		AddressCodec: addresscodec.NewBech32Codec(prefix),
		Authority:    authtypes.NewModuleAddress(GovModuleName).String(),
		NativeDenom:  sdk.DefaultBondDenom,
		keys:         keys,
		accounts:     map[string]sdk.AccAddress{},
	}
	if spec != nil {
		app.NativeDenom = spec.coin.Base
	}

	// mint funds test accounts through x/bank/testutil; the others are the
	// modules under test.
	perms := map[string][]string{minttypes.ModuleName: {authtypes.Minter}}
	for name, p := range opts.ModuleAccounts {
		perms[name] = p
	}
	app.AccountKeeper = authkeeper.NewAccountKeeper(enc.Codec, runtime.NewKVStoreService(keys[authtypes.StoreKey]),
		authtypes.ProtoBaseAccount, perms, app.AddressCodec, prefix, app.Authority)

	blocked := map[string]bool{}
	for name := range perms {
		blocked[authtypes.NewModuleAddress(name).String()] = true
	}
	app.BankKeeper = bankkeeper.NewBaseKeeper(enc.Codec, runtime.NewKVStoreService(keys[banktypes.StoreKey]),
		app.AccountKeeper, blocked, app.Authority, logger)

	app.modules = map[string]appmodule.AppModule{
		authtypes.ModuleName: auth.NewAppModule(enc.Codec, app.AccountKeeper, authsims.RandomGenesisAccounts),
		banktypes.ModuleName: bank.NewAppModule(enc.Codec, app.BankKeeper, app.AccountKeeper),
	}
	app.initOrder = []string{authtypes.ModuleName, banktypes.ModuleName}
	if opts.Upgrade {
		app.UpgradeKeeper = upgradekeeper.NewKeeper(map[int64]bool{}, runtime.NewKVStoreService(keys[upgradetypes.StoreKey]),
			enc.Codec, t.TempDir(), nil, app.Authority)
		app.modules[upgradetypes.ModuleName] = upgrade.NewAppModule(app.UpgradeKeeper, app.AddressCodec)
		app.initOrder = append(app.initOrder, upgradetypes.ModuleName)
	}

	if opts.Modules != nil {
		extra := opts.Modules(app)
		names := make([]string, 0, len(extra))
		for name, m := range extra {
			if _, dup := app.modules[name]; dup {
				t.Fatalf("chaintest: module %s is already part of the app", name)
			}
			app.modules[name] = m
			names = append(names, name)
		}
		sort.Strings(names)
		app.initOrder = append(app.initOrder, names...)
	}

	app.integ = integration.NewIntegrationApp(ctx, logger, keys, enc.Codec, app.modules)
	app.manager = module.NewManagerFromMap(app.modules)
	app.manager.SetOrderInitGenesis(app.initOrder...)
	app.manager.SetOrderExportGenesis(app.initOrder...)
	app.setCtx(sdk.UnwrapSDKContext(app.integ.Context()).WithIsCheckTx(false).WithEventManager(sdk.NewEventManager()))

	if err := app.registerServices(); err != nil {
		t.Fatalf("chaintest: %v", err)
	}
	if spec != nil {
		if err := app.applySpec(spec); err != nil {
			t.Fatalf("chaintest: %v", err)
		}
	}
	return app
}

// registerServices registers the Msg and Query services of every module on
// the routers of the integration app. Modules use either the appmodule form
// (RegisterServices(grpc.ServiceRegistrar)) or the older module form
// (RegisterServices(module.Configurator)); both are supported.
func (a *App) registerServices() error {
	reg := &serviceRegistrar{msg: a.integ.MsgServiceRouter(), query: a.integ.QueryHelper()}
	cfg := a.Configurator()
	for _, name := range a.initOrder {
		switch m := a.modules[name].(type) {
		case appmodule.HasServices:
			if err := m.RegisterServices(reg); err != nil {
				return fmt.Errorf("register services of %s: %w", name, err)
			}
		case module.HasServices:
			m.RegisterServices(cfg)
		}
	}
	return nil
}

// serviceRegistrar sends Msg services to the message router and every other
// service to the query router, the way the runtime module does.
type serviceRegistrar struct {
	msg   *baseapp.MsgServiceRouter
	query grpc.Server
}

func (r *serviceRegistrar) RegisterService(sd *gogogrpc.ServiceDesc, impl any) {
	if isMsgService(sd.ServiceName) {
		r.msg.RegisterService(sd, impl)
		return
	}
	r.query.RegisterService(sd, impl)
}

func isMsgService(name string) bool {
	return len(name) >= 4 && name[len(name)-4:] == ".Msg"
}

// setCtx moves the app to a new block context. Queries through QueryConn
// use the same context, so they see the same height and block time as
// messages do.
func (a *App) setCtx(ctx sdk.Context) {
	a.ctx = ctx
	a.integ.QueryHelper().Ctx = ctx
}

// Ctx returns the context of the app: the state of the current block, with
// its event manager.
func (a *App) Ctx() sdk.Context { return a.ctx }

// Context returns Ctx as a context.Context, for keeper methods.
func (a *App) Context() context.Context { return a.ctx }

// StoreService returns the store service of a store key given in Options.
func (a *App) StoreService(key string) corestore.KVStoreService {
	k, ok := a.keys[key]
	if !ok {
		a.T.Fatalf("chaintest: no store key %q; add it to Options.StoreKeys", key)
	}
	return runtime.NewKVStoreService(k)
}

// AuthorityBytes returns the governance module address as bytes, the form
// most keepers take.
func (a *App) AuthorityBytes() []byte { return authtypes.NewModuleAddress(GovModuleName) }

// Modules returns the module manager, with every module of the app.
func (a *App) Modules() *module.Manager { return a.manager }

// Configurator returns a module configurator over the routers of the app,
// for upgrade handlers that run migrations.
func (a *App) Configurator() module.Configurator {
	// The query side is the router behind QueryConn, so queries registered
	// here are the ones tests reach.
	return module.NewConfigurator(a.Codec, a.integ.MsgServiceRouter(), a.integ.QueryHelper().GRPCQueryRouter)
}

// QueryConn is a gRPC client connection to the query services of the app:
// pass it to the generated NewQueryClient of a module.
func (a *App) QueryConn() grpc.ClientConn { return a.integ.QueryHelper() }

// Account returns a stable test address for a name. The same name gives the
// same address in every test. Accounts of the chain spec come back with the
// address of the spec when it has one.
func (a *App) Account(name string) sdk.AccAddress {
	if addr, ok := a.accounts[name]; ok {
		return addr
	}
	addr := sdk.AccAddress(tmhash.SumTruncated([]byte("chaintest/" + name)))
	a.accounts[name] = addr
	return addr
}

// Address returns the bech32 string of an address with the prefix of the app.
func (a *App) Address(addr sdk.AccAddress) string {
	s, err := a.AddressCodec.BytesToString(addr)
	if err != nil {
		a.T.Fatalf("chaintest: %v", err)
	}
	return s
}

// Fund mints coins and sends them to an address through the bank module.
func (a *App) Fund(addr sdk.AccAddress, coins sdk.Coins) {
	a.T.Helper()
	if err := a.BankKeeper.MintCoins(a.ctx, minttypes.ModuleName, coins); err != nil {
		a.T.Fatalf("chaintest: fund %s: %v", addr, err)
	}
	if err := a.BankKeeper.SendCoinsFromModuleToAccount(a.ctx, minttypes.ModuleName, addr, coins); err != nil {
		a.T.Fatalf("chaintest: fund %s: %v", addr, err)
	}
}

// Balance returns the balance of an address in one denom.
func (a *App) Balance(addr sdk.AccAddress, denom string) math.Int {
	return a.BankKeeper.GetBalance(a.ctx, addr, denom).Amount
}

// Result is what a delivered message produced.
type Result struct {
	// Response is the message response, to unmarshal into the response type.
	Response *codectypes.Any
	// Events are the events the message emitted.
	Events []abci.Event
}

// Event returns the first event of a type, and whether there was one.
func (r Result) Event(typ string) (abci.Event, bool) {
	for _, e := range r.Events {
		if e.Type == typ {
			return e, true
		}
	}
	return abci.Event{}, false
}

// Attribute returns the value of an attribute of the first event of a type.
func (r Result) Attribute(typ, key string) (string, bool) {
	e, ok := r.Event(typ)
	if !ok {
		return "", false
	}
	for _, attr := range e.Attributes {
		if attr.Key == key {
			return attr.Value, true
		}
	}
	return "", false
}

// Deliver runs a message through the message router of the app, the way a
// transaction would run it, without signatures and fees. On failure the state
// changes of the message are discarded and the error is returned.
func (a *App) Deliver(msg sdk.Msg) (Result, error) {
	handler := a.integ.MsgServiceRouter().Handler(msg)
	if handler == nil {
		return Result{}, fmt.Errorf("chaintest: no handler for %s; is its module in Options.Modules?", sdk.MsgTypeURL(msg))
	}
	cache, write := a.ctx.CacheContext()
	cache = cache.WithEventManager(sdk.NewEventManager())
	res, err := handler(cache, msg)
	if err != nil {
		return Result{}, err
	}
	write()
	out := Result{Events: res.Events}
	a.ctx.EventManager().EmitEvents(cache.EventManager().Events())
	if len(res.MsgResponses) > 0 {
		out.Response = res.MsgResponses[0]
	}
	return out, nil
}

// MustDeliver is Deliver that fails the test on an error.
func (a *App) MustDeliver(msg sdk.Msg) Result {
	a.T.Helper()
	res, err := a.Deliver(msg)
	if err != nil {
		a.T.Fatalf("chaintest: deliver %s: %v", sdk.MsgTypeURL(msg), err)
	}
	return res
}

// Unpack unmarshals the response of a delivered message.
func (a *App) Unpack(res Result, into codec.ProtoMarshaler) {
	a.T.Helper()
	if res.Response == nil {
		a.T.Fatal("chaintest: the message returned no response")
	}
	if err := a.Codec.Unmarshal(res.Response.Value, into); err != nil {
		a.T.Fatalf("chaintest: unpack response: %v", err)
	}
}

// NextBlock moves the context to the next block height and time, so begin
// and end blockers and time based logic can be tested.
func (a *App) NextBlock() {
	h := a.ctx.BlockHeader()
	h.Height++
	h.Time = h.Time.Add(5_000_000_000) // 5 seconds
	a.setCtx(a.ctx.WithBlockHeader(h).WithHeaderInfo(coreheader.Info{Height: h.Height, Time: h.Time, ChainID: h.ChainID}))
	if _, err := a.manager.BeginBlock(a.ctx); err != nil {
		a.T.Fatalf("chaintest: begin block %d: %v", h.Height, err)
	}
	if _, err := a.manager.EndBlock(a.ctx); err != nil {
		a.T.Fatalf("chaintest: end block %d: %v", h.Height, err)
	}
}
