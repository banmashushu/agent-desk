package config

import (
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

// TestChildModelsAreKeptByAgent keeps the model chosen for each agent's
// children, and none for an agent the user chose none for.
func TestChildModelsAreKeptByAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	next := s.Get()
	next.ChildModels = ChildModels{Claude: " claude-sonnet-5-5 ", Codex: "gpt-5.5"}
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := again.Get()
	if got.ChildModel(agent.Claude) != "claude-sonnet-5-5" || got.ChildModel(agent.Codex) != "gpt-5.5" || got.ChildModel(agent.Antigravity) != "" {
		t.Fatalf("child models = %+v", got.ChildModels)
	}
}

func TestExtraProviderPermissionsAndChildModelsPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	zcode := agent.Provider("zcode")
	next := s.Get()
	next.SetPermission(zcode, agent.PermissionEdit)
	next.ChildModels.Set(zcode, "glm-5")
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := again.Get()
	if got.Permission(zcode) != agent.PermissionEdit {
		t.Fatalf("Permission(zcode) = %q, want edit", got.Permission(zcode))
	}
	if got.ChildModel(zcode) != "glm-5" {
		t.Fatalf("ChildModel(zcode) = %q, want glm-5", got.ChildModel(zcode))
	}
	if !got.Equal(next) {
		t.Fatalf("Equal = false; got=%+v want=%+v", got, next)
	}
	// Resetting back to default clears the sparse map entries cleanly.
	got.SetPermission(zcode, agent.DefaultPermission(zcode))
	got.ChildModels.Set(zcode, "")
	if len(got.ProviderPermissions) != 0 || len(got.ChildModels.Extra) != 0 {
		t.Fatalf("expected empty maps after reset, got perms=%+v models=%+v", got.ProviderPermissions, got.ChildModels.Extra)
	}
}
