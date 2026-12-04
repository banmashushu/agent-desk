package view

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestProviderMonogramAndName(t *testing.T) {
	agent.RegisterProviderInfo(agent.ProviderInfo{
		ID:        "zcode",
		Name:      "ZCode",
		Protocol:  agent.ProtocolCLI,
		AccentHex: "#6366F1",
		Enabled:   true,
	})
	defer agent.UnregisterProviderInfo("zcode")

	if got := providerName("zcode"); got != "ZCode" {
		t.Fatalf("providerName(zcode) = %q, want ZCode", got)
	}
	if got := providerMonogram("zcode"); got != "ZC" {
		t.Fatalf("providerMonogram(zcode) = %q, want ZC", got)
	}
	if got := providerMonogram("gemini-cli"); got != "GC" {
		t.Fatalf("providerMonogram(gemini-cli) = %q, want GC", got)
	}
	if got := providerMonogram("goose"); got != "GO" {
		t.Fatalf("providerMonogram(goose) = %q, want GO", got)
	}
}

func TestSettingsAgentsDiscoveryAndCustomForm(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	agents := []agent.ProviderInfo{
		{
			ID:        "zcode",
			Name:      "ZCode",
			Protocol:  agent.ProtocolCLI,
			Binary:    "/usr/local/bin/zcode",
			Args:      []string{"--prompt"},
			AccentHex: "#6366F1",
			AutoFound: true,
			Enabled:   true,
		},
	}
	var rescanCalls, testCalls, saveCalls, deleteCalls int

	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, "zcode"}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		Agents: AgentsHooks{
			List: func() []agent.ProviderInfo { return append([]agent.ProviderInfo(nil), agents...) },
			Rescan: func(context.Context) ([]agent.ProviderInfo, int) {
				rescanCalls++
				agents = append(agents, agent.ProviderInfo{
					ID:        "opencode",
					Name:      "OpenCode",
					Protocol:  agent.ProtocolACP,
					Binary:    "/opt/homebrew/bin/opencode",
					Args:      []string{"acp"},
					AccentHex: "#10B981",
					AutoFound: true,
					Enabled:   true,
				})
				return append([]agent.ProviderInfo(nil), agents...), 1
			},
			Toggle: func(_ context.Context, id agent.Provider, enabled bool) ([]agent.ProviderInfo, error) {
				for i := range agents {
					if agents[i].ID == id {
						agents[i].Enabled = enabled
					}
				}
				return append([]agent.ProviderInfo(nil), agents...), nil
			},
			Test: func(_ context.Context, id agent.Provider) (string, error) {
				testCalls++
				return "CLI · zcode 0.4.2", nil
			},
			Save: func(_ context.Context, ca config.CustomAgent) ([]agent.ProviderInfo, error) {
				saveCalls++
				agents = append(agents, agent.ProviderInfo{
					ID:       ca.ID,
					Name:     ca.Name,
					Protocol: ca.Protocol,
					Binary:   ca.Binary,
					Args:     ca.Args,
					Custom:   true,
					Enabled:  ca.Enabled,
				})
				return append([]agent.ProviderInfo(nil), agents...), nil
			},
			Delete: func(_ context.Context, id agent.Provider) ([]agent.ProviderInfo, error) {
				deleteCalls++
				next := agents[:0]
				for _, a := range agents {
					if a.ID != id {
						next = append(next, a)
					}
				}
				agents = next
				return append([]agent.ProviderInfo(nil), agents...), nil
			},
		},
	})
	m.OpenSettings()

	tt := ui.NewTester(m.Root, 1280, 3200)
	tt.Frame()

	if _, ok := tt.Find("ZCode"); !ok {
		t.Fatal("expected ZCode to be rendered in Settings AI Agents section")
	}

	// Click Test for ZCode.
	if err := tt.Click(locales.SettingsAgentsTest() + " ZCode"); err != nil {
		t.Fatalf("click test ZCode: %v", err)
	}
	tt.Frame()
	if testCalls != 1 {
		t.Fatalf("testCalls = %d, want 1", testCalls)
	}
	if _, ok := tt.Find(locales.SettingsAgentsTestOk("CLI · zcode 0.4.2")); !ok {
		t.Fatal("expected test result text after clicking Test")
	}

	// Click Rescan Installed Agents → discovers OpenCode.
	if err := tt.Click(locales.SettingsAgentsRescan()); err != nil {
		t.Fatalf("click rescan: %v", err)
	}
	tt.Frame()
	if rescanCalls != 1 {
		t.Fatalf("rescanCalls = %d, want 1", rescanCalls)
	}
	if _, ok := tt.Find("OpenCode"); !ok {
		t.Fatal("expected OpenCode to appear after rescan")
	}

	// Open Add Custom Agent form, populate state, and click Save & Enable.
	if err := tt.Click(locales.SettingsAgentsAdd()); err != nil {
		t.Fatalf("click add custom agent: %v", err)
	}
	tt.Frame()
	m.settings.agentFormID = "custom-cli"
	m.settings.agentFormName = "Custom CLI"
	m.settings.agentFormBinary = "/usr/local/bin/custom-cli"
	m.settings.agentFormProto = string(agent.ProtocolCLI)
	m.settings.agentFormArgs = "--prompt"
	tt.Frame()
	if err := tt.Click(locales.SettingsAgentsSave()); err != nil {
		t.Fatalf("click save custom agent: %v", err)
	}
	tt.Frame()
	if saveCalls != 1 {
		t.Fatalf("saveCalls = %d, want 1", saveCalls)
	}
	if _, ok := tt.Find("Custom CLI"); !ok {
		t.Fatal("expected Custom CLI to appear after save")
	}

	// Remove the custom agent.
	if err := tt.Click(locales.SettingsAgentsDelete() + " Custom CLI"); err != nil {
		t.Fatalf("click delete custom agent: %v", err)
	}
	tt.Frame()
	if deleteCalls != 1 {
		t.Fatalf("deleteCalls = %d, want 1", deleteCalls)
	}
	if _, ok := tt.Find("Custom CLI"); ok {
		t.Fatal("expected Custom CLI to disappear after delete")
	}
}

func TestOnboardingShowsAutoDiscoveredAgents(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.providers = []agent.Provider{"zcode"}
	m := NewModel(core)
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		Agents: AgentsHooks{
			List: func() []agent.ProviderInfo {
				return []agent.ProviderInfo{
					{
						ID:        "zcode",
						Name:      "ZCode",
						Protocol:  agent.ProtocolACP,
						Binary:    "/opt/homebrew/bin/zcode-acp-server",
						AutoFound: true,
						Enabled:   true,
					},
				}
			},
		},
	})
	m.OpenOnboarding()

	tt := ui.NewTester(m.Root, 1280, 900)
	tt.Frame()

	if _, ok := tt.Find("ZCode"); !ok {
		t.Fatal("expected ZCode to appear in onboarding Step 1")
	}
	if _, ok := tt.Find(locales.OnboardingCliNoneWarning()); ok {
		t.Fatal("should not show no-CLI warning when an auto-discovered agent is ready")
	}
}

func TestSettingsShowsDiscoveredAgentsInPermissionsAndChildModels(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	zcode := agent.Provider("zcode")
	agent.RegisterProviderInfo(agent.ProviderInfo{
		ID:       zcode,
		Name:     "ZCode",
		Protocol: agent.ProtocolACP,
		Enabled:  true,
	})
	defer agent.UnregisterProviderInfo(zcode)

	var toggledID agent.Provider
	var toggledState bool
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Codex, agent.Claude, agent.Antigravity, zcode}
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		Agents: AgentsHooks{
			Toggle: func(_ context.Context, id agent.Provider, enabled bool) ([]agent.ProviderInfo, error) {
				toggledID = id
				toggledState = enabled
				return nil, nil
			},
		},
	})
	m.OpenSettings()

	tt := ui.NewTester(m.Root, 1280, 3200)
	tt.Frame()

	// Expanding ZCode's unified agent card reveals both its permission and child model pickers.
	if err := tt.Click(locales.SettingsAgentsConfigure() + " ZCode"); err != nil {
		t.Fatalf("expand ZCode card: %v", err)
	}
	tt.Frame()

	if _, ok := tt.Find(locales.SettingsAgentPermission("ZCode")); !ok {
		t.Fatal("expected ZCode permission row inside expanded ZCode card")
	}
	if _, ok := tt.Find(locales.SettingsAgentChildModel("ZCode")); !ok {
		t.Fatal("expected ZCode child model row inside expanded ZCode card")
	}

	// Built-in engines (e.g. Codex) can also be toggled off directly from the unified AI Agents hub.
	flip(t, tt, "Codex")
	if toggledID != agent.Codex || toggledState {
		t.Fatalf("built-in toggle = (%q, %v), want (codex, false)", toggledID, toggledState)
	}
}
