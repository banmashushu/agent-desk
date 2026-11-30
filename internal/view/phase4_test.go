package view

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestProjectEnvironmentsSidebarPrefillAndAntigravity(t *testing.T) {
	dir := t.TempDir()
	projDir := filepath.Join(dir, "billing-service")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsStore, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	envs, err := config.OpenEnvironments(filepath.Join(dir, "environments.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envs.Save(config.Environment{
		Name:        "Billing Prod",
		Path:        projDir,
		Provider:    agent.Antigravity,
		Model:       "gemini-4-neon",
		Permission:  agent.PermissionEdit,
		Worktree:    true,
		SetupScript: "echo ready",
		Env:         map[string]string{"ENV_NAME": "prod"},
	}); err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	core.providers = []agent.Provider{agent.Codex, agent.Claude, agent.Antigravity}
	core.models = map[agent.Provider][]agent.Model{
		agent.Antigravity: {{ID: "gemini-4-neon", Name: "Gemini 4 Neon", IsDefault: true}},
	}

	m := NewModel(core)
	m.UseSettings(Settings{
		Store:        settingsStore,
		Environments: envs,
		Locale:       func() string { return "en" },
	})
	tt := ui.NewTester(m.Root, 1280, 900)

	// Pinned environment with 0 sessions still shows in the sidebar under its custom name.
	if !tt.HasText("Billing Prod") {
		t.Fatalf("saved environment missing from sidebar; texts = %q", tt.Texts())
	}

	// Clicking '+' on Billing Prod pre-fills the new session dialog with its environment settings.
	if err := tt.Click(locales.SidebarNewInProject("Billing Prod")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	req, ok := m.sessionRequest()
	if !ok {
		t.Fatalf("sessionRequest failed: %q", m.newSession.problem)
	}
	if req.Provider != agent.Antigravity || req.Cwd != projDir || req.Model != "gemini-4-neon" || !req.Worktree || req.SetupScript != "echo ready" || !slices.Equal(req.Env, []string{"ENV_NAME=prod"}) {
		t.Fatalf("prefilled request = %+v", req)
	}
	m.newSession.open = false
	tt.Frame()

	// Clicking Configure opens the environment modal with its fields populated, and Remove deletes it.
	if err := tt.Click(locales.EnvConfigure("Billing Prod")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !m.envDlg.open || m.envDlg.name != "Billing Prod" || m.envDlg.setupScript != "echo ready" {
		t.Fatalf("envDlg = %+v", m.envDlg)
	}
	if err := tt.Click(locales.EnvDelete()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.envDlg.open || len(envs.List()) != 0 {
		t.Fatalf("expected environment removed; open=%v list=%+v", m.envDlg.open, envs.List())
	}

	// With Antigravity available, built-in workflows include Antigravity templates.
	ws := m.workflows()
	if len(ws) != 7 || ws[4].key != "plan-build-agy" || ws[5].key != "build-review-agy" || ws[6].key != "compare-all" {
		t.Fatalf("workflows with Antigravity = %+v", ws)
	}
}
