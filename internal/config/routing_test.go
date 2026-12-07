package config

import (
	"path/filepath"
	"slices"
	"testing"

	"agent-desk/internal/agent"
)

func TestRoutingSettingsPersistenceAndNormalization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	def := st.Get().Routing
	if !def.AutoFallback || def.AutoFailoverAccount || def.MinHeadroomPercent != DefaultMinHeadroomPercent || def.BackgroundReservePercent != DefaultBackgroundReservePercent {
		t.Fatalf("unexpected default routing: %+v", def)
	}

	next := st.Get().Clone()
	next.Routing.AutoFailoverAccount = true
	next.Routing.FallbackOrder = []agent.Provider{agent.Antigravity, agent.Claude, "opencode"}
	next.Routing.MinHeadroomPercent = 10
	next.Routing.BackgroundReservePercent = 25
	next.Routing.TreeMaxCostUSD = 5.0
	next.Routing.DailyBudgetUSD = 20.0
	if next.Routing.Equal(def) {
		t.Fatal("Routing.Equal should detect changes")
	}
	// Verify Equal specifically checks AutoFailoverAccount.
	other := next.Routing.Clone()
	other.AutoFailoverAccount = false
	if next.Routing.Equal(other) {
		t.Fatal("Routing.Equal should detect AutoFailoverAccount difference")
	}
	if err := st.Save(next); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Get().Routing
	if !got.AutoFailoverAccount || !got.Equal(next.Routing) {
		t.Fatalf("reopened routing = %+v, want %+v", got, next.Routing)
	}

	eff := got.EffectiveOrder([]agent.Provider{agent.Codex, agent.Claude, "opencode", "zcode"})
	want := []agent.Provider{agent.Claude, "opencode", agent.Codex, "zcode"}
	if !slices.Equal(eff, want) {
		t.Fatalf("EffectiveOrder = %v, want %v", eff, want)
	}
}
