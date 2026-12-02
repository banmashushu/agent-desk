package config

import (
	"path/filepath"
	"slices"
	"testing"

	"agent-desk/internal/agent"
)

func TestEnvironmentsStoreRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "environments.json")
	store, err := OpenEnvironments(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.List()) != 0 {
		t.Fatalf("expected empty list, got %+v", store.List())
	}

	apiDir := filepath.Join(t.TempDir(), "src", "api")
	saved, err := store.Save(Environment{
		Name:        "Backend API",
		Path:        apiDir + string(filepath.Separator),
		Provider:    agent.Antigravity,
		Model:       "gemini-4-neon",
		Permission:  agent.PermissionEdit,
		Worktree:    true,
		SetupScript: "cp ../.env .",
		Env:         ParseEnvText("# comment\nFOO=bar\nAPI_PORT=8080\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID == "" || saved.Path != apiDir || saved.DisplayName() != "Backend API" {
		t.Fatalf("saved = %+v", saved)
	}
	if !slices.Equal(saved.EnvList(), []string{"API_PORT=8080", "FOO=bar"}) {
		t.Fatalf("EnvList = %v", saved.EnvList())
	}

	// Reopen from disk and verify persistence.
	reopened, err := OpenEnvironments(p)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.ByPath(apiDir)
	if !ok || got.ID != saved.ID || got.Provider != agent.Antigravity || got.SetupScript != "cp ../.env ." {
		t.Fatalf("reopened ByPath = %+v, %v", got, ok)
	}

	// Updating by same path updates in place rather than duplicating.
	updated, err := reopened.Save(Environment{Path: apiDir, Name: "Core API"})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != saved.ID || len(reopened.List()) != 1 {
		t.Fatalf("updated = %+v list=%+v", updated, reopened.List())
	}

	if err := reopened.Delete(saved.ID); err != nil {
		t.Fatal(err)
	}
	if len(reopened.List()) != 0 {
		t.Fatalf("expected empty after delete, got %+v", reopened.List())
	}
}
