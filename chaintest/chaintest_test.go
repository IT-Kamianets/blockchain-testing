package chaintest_test

import (
	"context"
	"os"
	"testing"
	"time"

	"cosmossdk.io/math"
	"github.com/IT-Kamianets/blockchain-core/upgrade"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	"github.com/IT-Kamianets/blockchain-testing/chaintest"
)

const spec = "testdata/chain.yaml"

func TestMain(m *testing.M) {
	// The SDK keeps the address prefix in a global config: the whole package
	// uses the prefix of its chain spec.
	if err := chaintest.UsePrefix("demo"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestSpecFundsAccountsAndSetsCoin(t *testing.T) {
	app := chaintest.NewApp(t, chaintest.Options{Spec: spec})
	if app.NativeDenom != "udemo" {
		t.Fatalf("native denom %s", app.NativeDenom)
	}
	alice := app.Account("alice")
	if got := app.Balance(alice, "udemo"); !got.Equal(math.NewInt(1_000_000_000)) {
		t.Fatalf("alice has %s udemo, want 1000 DEMO in base units", got)
	}
	m, ok := app.BankKeeper.GetDenomMetaData(app.Ctx(), "udemo")
	if !ok || m.Symbol != "DEMO" || m.Display != "demo" {
		t.Fatalf("coin metadata %+v", m)
	}
	if s := app.Address(alice); s[:5] != "demo1" {
		t.Fatalf("address %s does not use the spec prefix", s)
	}
	if app.Account("alice").String() != alice.String() {
		t.Fatal("Account must be stable")
	}
}

func TestDeliverRunsMessagesAndReturnsEvents(t *testing.T) {
	app := chaintest.NewApp(t, chaintest.Options{Spec: spec})
	alice, carol := app.Account("alice"), app.Account("carol")

	res := app.MustDeliver(&banktypes.MsgSend{
		FromAddress: app.Address(alice),
		ToAddress:   app.Address(carol),
		Amount:      sdk.NewCoins(sdk.NewInt64Coin("udemo", 250)),
	})
	if got := app.Balance(carol, "udemo"); !got.Equal(math.NewInt(250)) {
		t.Fatalf("carol has %s", got)
	}
	if v, ok := res.Attribute("transfer", "recipient"); !ok || v != app.Address(carol) {
		t.Fatalf("transfer event recipient %q %v; events %v", v, ok, res.Events)
	}
	var resp banktypes.MsgSendResponse
	app.Unpack(res, &resp)

	// A failing message changes nothing.
	before := app.Balance(alice, "udemo")
	_, err := app.Deliver(&banktypes.MsgSend{
		FromAddress: app.Address(carol),
		ToAddress:   app.Address(alice),
		Amount:      sdk.NewCoins(sdk.NewInt64Coin("udemo", 1_000_000)),
	})
	if err == nil {
		t.Fatal("sending more than the balance must fail")
	}
	if !app.Balance(alice, "udemo").Equal(before) || !app.Balance(carol, "udemo").Equal(math.NewInt(250)) {
		t.Fatal("a failed message must not change balances")
	}
}

func TestQueryConnAndFund(t *testing.T) {
	app := chaintest.NewApp(t, chaintest.Options{})
	dave := app.Account("dave")
	app.Fund(dave, sdk.NewCoins(sdk.NewInt64Coin("ugold", 7)))
	q := banktypes.NewQueryClient(app.QueryConn())
	res, err := q.Balance(context.Background(), &banktypes.QueryBalanceRequest{Address: app.Address(dave), Denom: "ugold"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Balance.Amount.Equal(math.NewInt(7)) {
		t.Fatalf("balance %s", res.Balance)
	}
	if _, err := app.Deliver(&upgradetypes.MsgSoftwareUpgrade{}); err == nil {
		t.Fatal("a message without a module must fail")
	}
}

func TestNextBlockAdvancesHeightAndTime(t *testing.T) {
	app := chaintest.NewApp(t, chaintest.Options{})
	h, tm := app.Ctx().BlockHeight(), app.Ctx().BlockTime()
	app.NextBlock()
	if app.Ctx().BlockHeight() != h+1 || !app.Ctx().BlockTime().After(tm) {
		t.Fatalf("height %d time %s", app.Ctx().BlockHeight(), app.Ctx().BlockTime())
	}
	if app.Ctx().HeaderInfo().Height != h+1 || !app.Ctx().HeaderInfo().Time.Equal(app.Ctx().BlockTime()) {
		t.Fatalf("header info %+v does not follow the block header", app.Ctx().HeaderInfo())
	}
}

func TestQueriesSeeTheCurrentBlock(t *testing.T) {
	app := chaintest.NewApp(t, chaintest.Options{})
	app.NextBlock()
	app.NextBlock()
	// A query handler runs with the context QueryConn uses; time based
	// queries (expiry, vesting) must see the same block as messages.
	q := banktypes.NewQueryClient(app.QueryConn())
	gina := app.Account("gina")
	app.Fund(gina, sdk.NewCoins(sdk.NewInt64Coin("ugold", 3)))
	app.NextBlock()
	res, err := q.Balance(context.Background(), &banktypes.QueryBalanceRequest{Address: app.Address(gina), Denom: "ugold"})
	if err != nil || !res.Balance.Amount.Equal(math.NewInt(3)) {
		t.Fatalf("balance after blocks %v %v", res, err)
	}
	if h := sdk.UnwrapSDKContext(app.Context()).BlockHeight(); h != 3 {
		t.Fatalf("height %d", h)
	}
}

func TestGenesisRoundTrip(t *testing.T) {
	build := func(t testing.TB) *chaintest.App { return chaintest.NewApp(t, chaintest.Options{Spec: spec}) }
	chaintest.GenesisRoundTrip(t, build, func(app *chaintest.App) {
		app.Fund(app.Account("erin"), sdk.NewCoins(sdk.NewInt64Coin("upoint", 42)))
	})
}

func TestRehearseUpgrade(t *testing.T) {
	app := chaintest.NewApp(t, chaintest.Options{Spec: spec, Upgrade: true})
	ran := false
	reg := upgrade.NewRegistry()
	reg.MustAdd(upgrade.Upgrade{
		Name: "v1.1.0",
		Handler: func(ctx context.Context, plan upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
			ran = true
			// The usual handler runs the module migrations.
			return app.Modules().RunMigrations(ctx, app.Configurator(), vm)
		},
	})
	chaintest.RehearseUpgrade(t, app, chaintest.UpgradeRehearsal{
		Registry: reg,
		Name:     "v1.1.0",
		Before:   func(a *chaintest.App) { a.Fund(a.Account("frank"), sdk.NewCoins(sdk.NewInt64Coin("udemo", 1))) },
		After: func(a *chaintest.App) {
			if !a.Balance(a.Account("frank"), "udemo").Equal(math.NewInt(1)) {
				t.Error("state before the upgrade was lost")
			}
		},
	})
	if !ran {
		t.Fatal("the upgrade handler did not run")
	}
}

func TestNetworkFromSpec(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a network")
	}
	n := chaintest.Network(t, chaintest.NetworkOptions{
		AppConfig:  chaintest.AppConfig(chaintest.AppConfigOptions{Prefix: "demo"}),
		Validators: 2,
		Spec:       spec,
	})
	if _, err := n.WaitForHeightWithTimeout(3, 60*time.Second); err != nil {
		t.Fatalf("network stopped: %v", err)
	}
	val := n.Validators[0]
	q := banktypes.NewQueryClient(val.ClientCtx)
	md, err := q.DenomMetadata(context.Background(), &banktypes.QueryDenomMetadataRequest{Denom: "udemo"})
	if err != nil || md.Metadata.Symbol != "DEMO" {
		t.Fatalf("coin metadata on the network: %v %v", md, err)
	}
	if val.ClientCtx.ChainID != "demo-local-1" {
		t.Fatalf("chain ID %s", val.ClientCtx.ChainID)
	}
	if len(n.Validators) != 2 {
		t.Fatalf("%d validators", len(n.Validators))
	}
}
