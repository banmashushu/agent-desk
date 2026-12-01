package view

import (
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestCompanionOpensCreatesSessionAndAppliesInstructions(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.companionFallback = config.Companion{
		Name:               "kun",
		Provider:           agent.Codex,
		DeliverAutomations: true,
		Instructions:       "Track releases and coordinate agents.",
	}
	tt := newTester(t, m)
	if !tt.HasText("kun") {
		t.Fatalf("companion row missing from sidebar: %q", tt.Texts())
	}
	if err := tt.Click("kun"); err != nil {
		t.Fatalf("click companion: %v", err)
	}
	tt.Frame()
	compID := m.companionSessionID()
	if compID == "" || m.selected != compID {
		t.Fatalf("companion session not created/selected: compID=%q selected=%q", compID, m.selected)
	}
	// Companion session should not duplicate under project groups in sidebarItems.
	for _, it := range m.sidebarItems() {
		if it.row.ID == compID {
			t.Fatalf("companion session %q should not duplicate inside project groups", compID)
		}
	}
	// First turn prepends configured instructions.
	*m.draft(compID) = "Check Harbor release"
	if err := m.SendDraft(); err != nil {
		t.Fatal(err)
	}
	sent := core.sentMessages()
	if len(sent) != 1 || sent[0].sessionID != compID {
		t.Fatalf("sent = %+v", sent)
	}
	if sent[0].text == "Check Harbor release" {
		t.Fatalf("expected companion instructions to be applied on first turn: %q", sent[0].text)
	}
	// Settings modal opens and saves name changes.
	m.openCompanionSettings()
	tt.Frame()
	if !tt.HasText(locales.CompanionSettings()) {
		t.Fatalf("companion settings modal did not open: %q", tt.Texts())
	}
	m.companionDlg.name = "DotBoss"
	m.saveCompanionFromModal(true)
	if got := m.companionConfig().EffectiveName(); got != "DotBoss" {
		t.Fatalf("saved companion name = %q, want DotBoss", got)
	}
}
