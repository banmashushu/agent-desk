package config

import (
	"path/filepath"
	"slices"
	"testing"

	"agent-desk/internal/agent"
)

func TestAccountsStoreSwitchAndEnvOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.json")
	st, err := OpenAccounts(path)
	if err != nil {
		t.Fatalf("OpenAccounts: %v", err)
	}
	a1, err := st.Save(Account{Name: "Company", Provider: agent.Claude, ConfigDir: "/tmp/claude-corp"})
	if err != nil {
		t.Fatalf("Save a1: %v", err)
	}
	a2, err := st.Save(Account{Name: "Personal", Provider: agent.Claude, ConfigDir: "/tmp/claude-home"})
	if err != nil {
		t.Fatalf("Save a2: %v", err)
	}
	if active, ok := st.ActiveFor(agent.Claude); !ok || active.ID != a1.ID {
		t.Fatalf("ActiveFor = %+v, want %s", active, a1.ID)
	}
	if alt, ok := st.NextAlternative(agent.Claude); !ok || alt.ID != a2.ID {
		t.Fatalf("NextAlternative = %+v, want %s", alt, a2.ID)
	}
	if _, err := st.SetActive(agent.Claude, a2.ID); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	env := st.EnvFor(agent.Claude)
	if !slices.Contains(env, "CLAUDE_CONFIG_DIR=/tmp/claude-home") {
		t.Fatalf("EnvFor = %v, want CLAUDE_CONFIG_DIR=/tmp/claude-home", env)
	}
	// Deleting the active account must promote the remaining account to active.
	if err := st.Delete(a2.ID); err != nil {
		t.Fatalf("Delete a2: %v", err)
	}
	remaining := st.ForProvider(agent.Claude)
	if len(remaining) != 1 || remaining[0].ID != a1.ID || !remaining[0].Active {
		t.Fatalf("after deleting active account, remaining = %+v, want a1 active", remaining)
	}
}
