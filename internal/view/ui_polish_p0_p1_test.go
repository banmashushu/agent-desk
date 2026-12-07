package view

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestP0AComposerShiftTabPlanPinnedSnippetAndContextPopover(t *testing.T) {
	core := newFakeCore()
	snaps := core.Sessions()
	snaps[0].Usage = agent.Usage{
		Input:         12000,
		Output:        3000,
		ContextUsed:   40000,
		ContextWindow: 100000,
	}
	core.replace(snaps)

	snippets, err := config.OpenSnippets(filepath.Join(t.TempDir(), "snippets.json"))
	if err != nil {
		t.Fatal(err)
	}
	sn, err := snippets.Add(config.Snippet{Name: "Quick Check", Text: "Run go test -race ./..."})
	if err != nil {
		t.Fatal(err)
	}
	if pinned, err := snippets.TogglePin(sn.ID); err != nil || !pinned {
		t.Fatalf("TogglePin = (%v, %v), want (true, nil)", pinned, err)
	}

	m := NewModel(core)
	m.settings.hooks = &Settings{Snippets: snippets}
	tt := newTester(t, m)

	// 1. Pinned snippet appears right in the dual-row composer toolbar and inserts on click.
	if err := tt.Click("Quick Check"); err != nil {
		t.Fatalf("click pinned snippet chip: %v", err)
	}
	tt.Frame()
	if got := *m.draft("s-claude"); !strings.Contains(got, "Run go test -race ./...") {
		t.Fatalf("draft after pinned snippet = %q", got)
	}

	// 2. Plan mode pill in composer toolbar toggles Plan Mode.
	if err := tt.Click(locales.PlanModeLabel() + " (Shift+Tab)"); err != nil {
		t.Fatalf("click Plan Mode pill: %v", err)
	}
	tt.Frame()
	if s, _ := m.Selected(); !s.PlanMode {
		t.Fatalf("expected PlanMode=true after clicking toolbar Plan pill")
	}

	// 3. Interactive context meter shows 40% and opens popover with /compact button.
	if !tt.HasText("40%") {
		t.Fatalf("expected 40%% next to context meter ring")
	}
	tip := locales.ContextDetail("40", compactCount(40000), compactCount(100000))
	if err := tt.Click(tip); err != nil {
		t.Fatalf("click context meter: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.SlashCompact()) {
		t.Fatalf("expected Compact button inside context popover")
	}
}

func TestP0BToolVisualClassificationANSIAndFindAutoExpand(t *testing.T) {
	if got := classifyToolVisual("Edit internal/view/chat.go", "+added\n-removed"); got != toolVisualEdit {
		t.Fatalf("classifyToolVisual(Edit) = %v, want toolVisualEdit", got)
	}
	if got := classifyToolVisual("go test ./...", "ok"); got != toolVisualBash {
		t.Fatalf("classifyToolVisual(go test) = %v, want toolVisualBash", got)
	}
	if got := stripANSICodes("\x1b[32mPASS\x1b[0m"); got != "PASS" {
		t.Fatalf("stripANSICodes = %q, want PASS", got)
	}
	add, del := countInlineDiffLines("@@ -1,2 +1,3 @@\n--- a/x.go\n+++ b/x.go\n-old\n+new1\n+new2\n")
	if add != 2 || del != 1 {
		t.Fatalf("countInlineDiffLines = (+%d, -%d), want (+2, -1)", add, del)
	}

	// Find auto-expands a collapsed tool call when stepping to a match inside it.
	core := newFakeCore()
	snaps := core.Sessions()
	snaps[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "check diff"},
		{ID: "t1", Kind: agent.ItemTool, Title: "Edit app.go", Text: "@@ -1 +1 @@\n-oldSecretToken\n+newToken"},
	}
	core.replace(snaps)
	m := NewModel(core)
	tt := newTester(t, m)

	rk := rowKey("s-claude", "t1")
	if m.openTools[rk] {
		t.Fatal("tool should start collapsed")
	}
	m.findOpen = true
	m.findQuery = "oldSecretToken"
	tt.Frame()
	if !m.openTools[rk] {
		t.Fatal("expected findBar match to auto-expand collapsed tool card")
	}
}

func TestP0CRightPanelSingleRowIconRailAndRelativeAge(t *testing.T) {
	if got := formatRelativeAge(30 * time.Second); got != "now" {
		t.Fatalf("formatRelativeAge(30s) = %q", got)
	}
	if got := formatRelativeAge(12 * time.Minute); got != "12m" {
		t.Fatalf("formatRelativeAge(12m) = %q", got)
	}
	if got := formatRelativeAge(5 * time.Hour); got != "5h" {
		t.Fatalf("formatRelativeAge(5h) = %q", got)
	}

	core := newFakeCore()
	m := NewModel(core)
	m.panelOpen = true
	tt := ui.NewTester(m.Root, 1180, 820)
	tt.Frame()

	labels := []string{
		locales.PanelTabChanges(),
		locales.PanelTabBranch(),
		locales.PanelTabTasks(),
		locales.PanelTabFiles(),
		locales.PanelTabHelper(),
		locales.PanelTabPorts(),
	}
	first, ok := tt.Find(labels[0])
	if !ok {
		t.Fatalf("missing first right-panel tab %q", labels[0])
	}
	for _, lbl := range labels[1:] {
		r, ok := tt.Find(lbl)
		if !ok {
			t.Fatalf("missing right-panel tab %q", lbl)
		}
		if math.Abs(float64(r.Y-first.Y)) > 1.5 {
			t.Fatalf("right-panel tab %q wrapped to a second row: first=%+v cur=%+v", lbl, first, r)
		}
	}
}

func TestP1DualPaneSettingsSearchAccountsCRUDAndColorMode(t *testing.T) {
	// Verify ColorMode & Density theme generation.
	lightLocked := themeForAppearance(config.Appearance{ColorMode: config.ColorModeLight, Density: config.DensityCompact})
	if lightLocked.Tokens(true).BgContainer != lightLocked.Tokens(false).BgContainer {
		t.Fatal("ColorModeLight should force light surface colors even in OS dark mode")
	}
	if lightLocked.Tokens(false).BorderRadius != 8 {
		t.Fatalf("DensityCompact BorderRadius = %v, want 8", lightLocked.Tokens(false).BorderRadius)
	}
	darkLocked := themeForAppearance(config.Appearance{ColorMode: config.ColorModeDark, Density: config.DensityComfortable})
	if darkLocked.Tokens(false).BgContainer != darkLocked.Tokens(true).BgContainer {
		t.Fatal("ColorModeDark should force dark surface colors even in OS light mode")
	}
	if darkLocked.Tokens(false).BgContainer == lightLocked.Tokens(false).BgContainer {
		t.Fatal("ColorModeDark and ColorModeLight must produce distinct surface palettes")
	}

	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	accts := config.NewMemoryAccountsStore()
	core := newFakeCore()
	m := NewModel(core)
	m.SetAccountsStore(accts)
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		Remote: RemoteHooks{
			Apply: func(config.RemoteSettings) error { return nil },
		},
	})
	m.OpenSettings()

	tt := ui.NewTester(m.Root, 1280, 1400)
	tt.Frame()

	// 1. Clicking left category "Appearance" isolates Appearance section.
	if err := tt.Click(locales.SettingsNavAppearance()); err != nil {
		t.Fatalf("click Appearance category: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.SettingsColorMode()) || !tt.HasText(locales.SettingsDensity()) {
		t.Fatalf("Appearance category missing color mode or density controls")
	}
	if tt.HasText(locales.SettingsRemoteTitle()) {
		t.Fatalf("Remote section should be hidden while Appearance category is selected")
	}

	// 2. Typing "feishu" in Settings search jumps straight to Remote & IM section.
	m.settings.searchQuery = "feishu"
	tt.Frame()
	if !tt.HasText(locales.SettingsRemoteTitle()) {
		t.Fatalf("expected Settings search 'feishu' to reveal Remote section")
	}
	if tt.HasText(locales.SettingsColorMode()) {
		t.Fatalf("expected Appearance section to be filtered out for query 'feishu'")
	}

	// 3. Switch to AI Agents & Accounts and test Add / Edit / Switch / Delete account CRUD.
	if err := tt.Click(locales.SettingsNavAgents()); err != nil {
		t.Fatalf("click Agents & Accounts category: %v", err)
	}
	tt.Frame()
	m.settings.acctEditName = "Work Account"
	m.settings.acctEditProv = agent.Claude
	m.settings.acctEditDir = "/tmp/claude-work"
	m.settings.acctEditEnv = "API_TIER=pro"
	tt.Frame()
	if err := tt.Click(locales.AccountsAdd()); err != nil {
		t.Fatalf("click Add account: %v", err)
	}
	tt.Frame()
	saved := accts.ForProvider(agent.Claude)
	if len(saved) != 1 || saved[0].Name != "Work Account" || saved[0].ConfigDir != "/tmp/claude-work" {
		t.Fatalf("saved accounts = %+v", saved)
	}

	// Delete the account right from Settings.
	if err := tt.Click(locales.SquadsDelete() + " Work Account"); err != nil {
		t.Fatalf("click Delete account: %v", err)
	}
	tt.Frame()
	if len(accts.ForProvider(agent.Claude)) != 0 {
		t.Fatalf("expected account to be deleted, remaining = %+v", accts.ForProvider(agent.Claude))
	}
}
