package chaintest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/cosmos/cosmos-sdk/types/module"
)

// ExportGenesis returns the exported genesis state of every module of the app
// that has one, by module name.
func (a *App) ExportGenesis() map[string]json.RawMessage {
	a.T.Helper()
	out := map[string]json.RawMessage{}
	for _, name := range a.initOrder {
		m, ok := a.modules[name].(module.HasGenesis)
		if !ok {
			continue
		}
		out[name] = m.ExportGenesis(a.ctx, a.Codec)
	}
	return out
}

// ValidateGenesis runs the genesis validation of every module over a state.
func (a *App) ValidateGenesis(state map[string]json.RawMessage) error {
	for _, name := range a.initOrder {
		bz, ok := state[name]
		if !ok {
			continue
		}
		m, ok := a.modules[name].(module.HasGenesisBasics)
		if !ok {
			continue
		}
		if err := m.ValidateGenesis(a.Codec, nil, bz); err != nil {
			return fmt.Errorf("genesis of %s: %w", name, err)
		}
	}
	return nil
}

// InitGenesis stores a genesis state, module by module in genesis order.
func (a *App) InitGenesis(state map[string]json.RawMessage) {
	a.T.Helper()
	for _, name := range a.initOrder {
		bz, ok := state[name]
		if !ok {
			continue
		}
		if m, ok := a.modules[name].(module.HasGenesis); ok {
			m.InitGenesis(a.ctx, a.Codec, bz)
		}
	}
}

// GenesisRoundTrip checks that the state survives an export and an import:
// build makes a new app, fill puts state into it (accounts, balances, module
// records). The exported genesis must be valid, and a second app initialised
// from it must export exactly the same genesis.
func GenesisRoundTrip(t testing.TB, build func(testing.TB) *App, fill func(*App)) {
	t.Helper()
	first := build(t)
	if fill != nil {
		fill(first)
	}
	exported := first.ExportGenesis()
	if err := first.ValidateGenesis(exported); err != nil {
		t.Fatalf("chaintest: exported genesis is not valid: %v", err)
	}

	second := build(t)
	second.InitGenesis(exported)
	again := second.ExportGenesis()
	for name, want := range exported {
		got, ok := again[name]
		if !ok {
			t.Errorf("chaintest: %s exported nothing after the import", name)
			continue
		}
		if !jsonEqual(want, got) {
			t.Errorf("chaintest: genesis of %s changed in the round trip:\nbefore %s\nafter  %s", name, want, got)
		}
	}
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}
