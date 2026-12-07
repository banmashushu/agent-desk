package view

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/tasks"
	"agent-desk/locales"
)

func TestSettingsScrollLayoutDoesNotOverlapHeader(t *testing.T) {
	r := newSettingsRig(t)
	// Populate many archived sessions so the settings content is far taller than
	// a normal desktop viewport (reproducing the screenshot overflow bug).
	for i := 0; i < 20; i++ {
		r.core.archived = append(r.core.archived, agent.Snapshot{
			ID:       fmt.Sprintf("arch-%02d", i),
			Provider: agent.Claude,
			Title:    fmt.Sprintf("Archived conversation #%02d", i),
			Cwd:      "/tmp/project",
		})
	}
	r.m.OpenSettings()
	tt := ui.NewTester(r.m.Root, 1180, 720)
	tt.Frame()

	// Verify exact geometry: left nav and right content must start strictly
	// below the header bar and never sink to the vertical middle or overlap the
	// header search input.
	hdrBox, ok := tt.Find(locales.SettingsSearchPlaceholder())
	if !ok {
		t.Fatalf("missing header search input %q", locales.SettingsSearchPlaceholder())
	}
	navBox, ok := tt.Find(locales.SettingsNavAll())
	if !ok {
		t.Fatalf("missing left nav %q", locales.SettingsNavAll())
	}
	genBox, ok := tt.Find(locales.SettingsGeneral())
	if !ok {
		t.Fatalf("missing General section heading %q", locales.SettingsGeneral())
	}
	hdrBottom := hdrBox.Y + hdrBox.H
	if navBox.Y < hdrBottom || navBox.Y > hdrBottom+80 {
		t.Fatalf("left nav Y=%.1f should sit just below header bottom=%.1f", navBox.Y, hdrBottom)
	}
	if genBox.Y < hdrBottom || genBox.Y > hdrBottom+120 {
		t.Fatalf("right content Y=%.1f should start cleanly below header bottom=%.1f", genBox.Y, hdrBottom)
	}
	// Clicking the left nav item must work cleanly (not covered by overflowing content).
	if err := tt.Click(locales.SettingsNavStorage()); err != nil {
		t.Fatalf("click Storage nav tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Archived conversation #00") {
		t.Fatalf("expected archived list visible in Storage tab: %q", strings.Join(tt.Texts(), " | "))
	}
	// Switching back to AI Agents must also work cleanly at normal 720px height.
	if err := tt.Click(locales.SettingsNavAgents()); err != nil {
		t.Fatalf("click Agents nav tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.SettingsAgentsTitle()) {
		t.Fatalf("expected AI Agents section visible after switching tab")
	}
}

func TestDefaultModelSettingPersistsAndAppliesToNewSessions(t *testing.T) {
	r := newSettingsRig(t)
	work := t.TempDir()
	r.m.home = work
	r.core.models = map[agent.Provider][]agent.Model{
		agent.Codex: {
			{ID: "gpt-5.3-codex", Name: "GPT-5.3 Codex"},
			{ID: "gpt-5.4-codex", Name: "GPT-5.4 Codex"},
		},
		agent.Claude: {
			{ID: "claude-sonnet-4-5", Name: "Claude Sonnet 4.5"},
			{ID: "claude-opus-4-6", Name: "Claude Opus 4.6"},
		},
	}

	// 1. Configure default models via Settings -> AI Agents -> Configure drawer.
	r.m.OpenSettings()
	tt := ui.NewTester(r.m.Root, 1280, 1200)
	if err := tt.Click(locales.SettingsNavAgents()); err != nil {
		t.Fatalf("click AI Agents nav: %v", err)
	}
	tt.Frame()

	if err := tt.Click(locales.SettingsAgentsConfigure() + " Claude"); err != nil {
		t.Fatalf("expand Claude drawer: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.SettingsClaudeDefaultModel()) {
		t.Fatalf("expected Claude default model row %q in %q", locales.SettingsClaudeDefaultModel(), tt.Texts())
	}
	clickRole(t, tt, ui.RolePopUpButton, locales.SettingsClaudeDefaultModel())
	tt.Frame()
	if err := tt.Click("Claude Opus 4.6"); err != nil {
		t.Fatalf("select Claude Opus 4.6: %v", err)
	}
	tt.Frame()

	if got := r.store.Get().DefaultModel(agent.Claude); got != "claude-opus-4-6" {
		t.Fatalf("persisted Claude DefaultModel = %q, want claude-opus-4-6", got)
	}
	if !tt.HasText(locales.SettingsAgentsSummaryModel("claude-opus-4-6")) {
		t.Fatalf("expected default model summary on agent card, got %q", tt.Texts())
	}

	// 2. Also set Codex default model directly in store and verify new draft
	//    picks it up and updates when switching providers.
	cur := r.store.Get().Clone()
	cur.DefaultModels.Set(agent.Codex, "gpt-5.4-codex")
	if err := r.store.Save(cur); err != nil {
		t.Fatal(err)
	}

	r.m.CloseSettings()
	r.m.openNewSessionAt(work)
	if got := r.m.newSession.model; got != "gpt-5.4-codex" {
		t.Fatalf("draft Codex default model = %q, want gpt-5.4-codex", got)
	}

	// Switching draft provider to Claude switches to Claude's default model.
	r.m.setDraftProvider(1) // Claude
	if got := r.m.newSession.model; got != "claude-opus-4-6" {
		t.Fatalf("draft Claude default model after switch = %q, want claude-opus-4-6", got)
	}

	req, ok := r.m.sessionRequest()
	if !ok {
		t.Fatalf("sessionRequest failed: %q", r.m.newSession.problem)
	}
	if req.Model != "claude-opus-4-6" {
		t.Fatalf("NewSessionRequest.Model = %q, want claude-opus-4-6", req.Model)
	}

	// 3. Task Board manual start & dependency auto-start apply the configured
	//    per-engine DefaultModel (and respect project Environment overrides).
	ts := tasks.NewMemoryStore()
	r.m.SetTasksStore(ts)
	t1, err := ts.Save(tasks.Task{
		Title:      "API schema",
		ProjectDir: work,
		Provider:   agent.Claude,
		Status:     tasks.StatusTodo,
	})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := ts.Save(tasks.Task{
		Title:      "Frontend integration",
		ProjectDir: work,
		Provider:   agent.Codex,
		Status:     tasks.StatusTodo,
		DependsOn:  []string{t1.ID},
		AutoStart:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = t2

	r.m.startBoardTask(t1)
	if len(r.core.requests) != 1 || r.core.requests[0].Model != "claude-opus-4-6" {
		t.Fatalf("task board manual start requests = %+v, want Model=claude-opus-4-6", r.core.requests)
	}

	// Completing t1 auto-starts t2 using Codex's configured default model.
	r.m.completeBoardTask(t1.ID)
	if len(r.core.requests) != 2 || r.core.requests[1].Provider != agent.Codex || r.core.requests[1].Model != "gpt-5.4-codex" {
		t.Fatalf("task board auto-start requests = %+v, want Codex Model=gpt-5.4-codex", r.core.requests)
	}
}

func TestHasNewerCLIVersionSemverComparison(t *testing.T) {
	cases := []struct {
		installed string
		latest    string
		want      bool
	}{
		{"2.1.332 (Claude Code)", "2.1.340", true},
		{"2.1.340 (Claude Code)", "2.1.340", false},
		{"2.1.341 (Claude Code)", "2.1.340", false},
		{"codex-cli 0.172.0", "0.173.0", true},
		{"codex-cli 0.172.0", "0.172.0", false},
		{"1.0.0-beta.1", "1.0.0", true},
		{"1.0.0", "1.0.0-beta.1", false},
		{"1.5.20", "", false},
		{"", "1.5.20", false},
		{"dev-build", "1.5.20", false},
	}
	for _, tc := range cases {
		if got := hasNewerCLIVersion(tc.installed, tc.latest); got != tc.want {
			t.Errorf("hasNewerCLIVersion(%q, %q) = %v, want %v", tc.installed, tc.latest, got, tc.want)
		}
	}
}

func TestCLIUpgradeAllOnlyUpgradesOutdatedCLIs(t *testing.T) {
	r := newSettingsRig(t)
	r.m.settings.hooks.InUse = config.Tools{
		Claude: "/usr/local/bin/claude",
		Codex:  "/opt/homebrew/bin/codex",
	}
	versions := map[string]string{
		"/usr/local/bin/claude":   "2.1.100 (Claude Code)",
		"/opt/homebrew/bin/codex": "codex-cli 0.172.0",
	}
	latest := map[string]string{
		"claude": "2.1.105",
		"codex":  "0.172.0",
	}
	var upgraded []string
	r.m.probeCLI = func(_ context.Context, bin string) string { return versions[bin] }
	r.m.probeCLILatest = func(_ context.Context, key, _ string) string { return latest[key] }
	r.m.upgradeCLI = func(_ context.Context, key, bin string) (string, error) {
		upgraded = append(upgraded, key)
		if key == "claude" {
			versions[bin] = "2.1.105 (Claude Code)"
		}
		return "ok", nil
	}

	r.m.OpenSettings()
	if r.m.upgradeableCLICount() != 1 {
		t.Fatalf("upgradeableCLICount = %d, want 1", r.m.upgradeableCLICount())
	}
	r.m.upgradeAllCLIs()
	if len(upgraded) != 1 || upgraded[0] != "claude" {
		t.Fatalf("upgraded = %v, want only [claude]", upgraded)
	}
	if r.m.upgradeableCLICount() != 0 {
		t.Fatalf("upgradeableCLICount after upgrade = %d, want 0", r.m.upgradeableCLICount())
	}
}
