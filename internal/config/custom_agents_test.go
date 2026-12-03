package config

import (
	"errors"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

func TestCustomAgentsStoreCRUDAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agents.json")
	st, err := OpenCustomAgents(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := st.Upsert(CustomAgent{
		ID:       "zcode",
		Name:     "ZCode",
		Binary:   "/usr/local/bin/zcode",
		Protocol: agent.ProtocolAuto,
		Enabled:  true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnabled("opencode", false); err != nil {
		t.Fatal(err)
	}

	// Reload from disk and verify persistence.
	st2, err := OpenCustomAgents(path)
	if err != nil {
		t.Fatal(err)
	}
	list := st2.List()
	if len(list) != 1 || list[0].ID != "zcode" || list[0].Binary != "/usr/local/bin/zcode" || !list[0].Enabled {
		t.Fatalf("unexpected custom agents after reload: %+v", list)
	}
	if !st2.IsDisabled("opencode") {
		t.Fatal("expected opencode to remain disabled after reload")
	}

	// Re-enabling opencode clears disabled flag; deleting zcode removes it.
	if err := st2.SetEnabled("opencode", true); err != nil {
		t.Fatal(err)
	}
	if st2.IsDisabled("opencode") {
		t.Fatal("expected opencode enabled")
	}
	if err := st2.Delete("zcode"); err != nil {
		t.Fatal(err)
	}
	if len(st2.List()) != 0 {
		t.Fatalf("expected empty custom agents after delete, got %+v", st2.List())
	}

	// Built-in IDs cannot be overwritten as custom agents.
	if err := st2.Upsert(CustomAgent{ID: agent.Claude, Binary: "/bin/claude", Enabled: true}); err == nil {
		t.Fatal("expected error when upserting built-in provider id")
	}
}

// Codex's app-server protocol drives only the built-in Codex agent: a custom
// agent set to it is refused when saved, not run as a plain prompt CLI.
func TestCustomAgentsRefuseTheCodexProtocolAndBadPermissions(t *testing.T) {
	st, err := OpenCustomAgents(filepath.Join(t.TempDir(), "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Upsert(CustomAgent{ID: "my-codex", Binary: "/opt/bin/my-codex", Protocol: agent.ProtocolCodex, Enabled: true}); !errors.Is(err, ErrCustomCodexProtocol) {
		t.Fatalf("codex protocol = %v", err)
	}
	if err := st.Upsert(CustomAgent{ID: "mycli", Binary: "/opt/bin/mycli", Protocol: agent.ProtocolCLI,
		PermissionArgs: map[agent.Permission][]string{"yolo": {"--x"}}}); err == nil {
		t.Fatal("an unknown permission was saved")
	}
	if err := st.Upsert(CustomAgent{ID: "mycli", Binary: "/opt/bin/mycli", Protocol: agent.ProtocolCLI, Enabled: true,
		PermissionArgs: map[agent.Permission][]string{agent.PermissionPlan: {"--read-only"}}}); err != nil {
		t.Fatal(err)
	}
	if list := st.List(); len(list) != 1 || list[0].PermissionArgs[agent.PermissionPlan][0] != "--read-only" {
		t.Fatalf("list = %+v", list)
	}
}
