package view

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestTheComposerChangesTheSessionsPermission(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core) // the Claude session, which asks
	tt := newTester(t, m)
	if err := tt.Click(locales.ComposerSessionSettings()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	for _, want := range []string{locales.PlanModeLabel(), locales.PlanModeDesc(), locales.PermissionEditClaude(), locales.PermissionAutoClaude()} {
		if !tt.HasText(want) {
			t.Errorf("the popover lacks %q", want)
		}
	}
	if err := tt.Click(locales.PlanModeLabel()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s, _ := m.Selected(); !s.PlanMode {
		t.Fatalf("expected PlanMode=true, got %+v", s)
	}
	// Plan Mode badge is visible in composer and clicking Exit turns it off.
	if err := tt.Click(locales.PlanModeExit()); err != nil {
		t.Fatalf("clicking plan exit chip: %v", err)
	}
	tt.Frame()
	if s, _ := m.Selected(); s.PlanMode {
		t.Fatalf("expected PlanMode=false after clicking exit chip, got %+v", s)
	}
}

func TestCodexApprovalAndPlanOptions(t *testing.T) {
	opts := approvalPermissionOptions(agent.Codex)
	if len(opts) != 3 || opts[0].Value != string(agent.PermissionAsk) || opts[1].Detail != locales.PermissionEditCodex() ||
		opts[2].Label != locales.PermissionAuto() || opts[2].Detail != locales.PermissionAutoCodex() {
		t.Fatalf("approval options = %+v", opts)
	}
	all := permissionOptions(agent.Codex)
	if len(all) != 4 || all[0].Value != string(agent.PermissionPlan) {
		t.Fatalf("all options = %+v", all)
	}
}

func TestAFailedPermissionChangeSaysSo(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	core.failControls(errors.New("gone"))
	if err := tt.Click(locales.ComposerSessionSettings()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.PermissionEdit()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !tt.HasText(locales.PermissionFailed()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}
