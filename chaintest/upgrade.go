package chaintest

import (
	"testing"

	"github.com/IT-Kamianets/blockchain-core/upgrade"
	"github.com/cosmos/cosmos-sdk/types/module"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
)

// UpgradeRehearsal describes one software upgrade to rehearse.
type UpgradeRehearsal struct {
	// Registry holds the upgrades of the chain, as the app registers them.
	Registry *upgrade.Registry
	// Name is the upgrade to run, a version such as "v1.1.0".
	Name string
	// FromVersions are the module consensus versions before the upgrade.
	// Modules left out keep their current version, so their migrations do
	// not run. Set an older version to run a module's migrations.
	FromVersions module.VersionMap
	// Before prepares the old state, for example records in the old format.
	Before func(*App)
	// After checks the state once the upgrade ran.
	After func(*App)
}

// RehearseUpgrade schedules an upgrade, runs its handler through the real
// x/upgrade keeper and checks the result. The app must be built with
// Options.Upgrade. It fails the test when the upgrade is not registered, the
// handler fails, or x/upgrade does not record it as done.
func RehearseUpgrade(t testing.TB, app *App, r UpgradeRehearsal) {
	t.Helper()
	if app.UpgradeKeeper == nil {
		t.Fatal("chaintest: RehearseUpgrade needs an app built with Options.Upgrade")
	}
	if _, ok := r.Registry.Get(r.Name); !ok {
		t.Fatalf("chaintest: upgrade %s is not in the registry (registered: %v)", r.Name, r.Registry.Names())
	}
	r.Registry.Register(app.UpgradeKeeper)

	ctx := app.Ctx()
	current := app.manager.GetVersionMap()
	for name, v := range r.FromVersions {
		current[name] = v
	}
	if err := app.UpgradeKeeper.SetModuleVersionMap(ctx, current); err != nil {
		t.Fatalf("chaintest: set module versions: %v", err)
	}
	if r.Before != nil {
		r.Before(app)
	}

	plan := upgradetypes.Plan{Name: r.Name, Height: ctx.BlockHeight() + 1, Info: "chaintest rehearsal"}
	if err := app.UpgradeKeeper.ScheduleUpgrade(ctx, plan); err != nil {
		t.Fatalf("chaintest: schedule %s: %v", r.Name, err)
	}
	app.NextBlock()
	if err := app.UpgradeKeeper.ApplyUpgrade(app.Ctx(), plan); err != nil {
		t.Fatalf("chaintest: upgrade %s failed: %v", r.Name, err)
	}
	done, err := app.UpgradeKeeper.GetDoneHeight(app.Ctx(), r.Name)
	if err != nil || done == 0 {
		t.Fatalf("chaintest: x/upgrade does not record %s as done (height %d, %v)", r.Name, done, err)
	}
	if r.After != nil {
		r.After(app)
	}
}
