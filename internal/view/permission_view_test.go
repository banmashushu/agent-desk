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
	for _, want := range []string{locales.PermissionPlan(), locales.PermissionPlanDetail(), locales.PermissionEditClaude(), locales.PermissionAutoClaude()} {
		if !tt.HasText(want) {
			t.Errorf("the popover lacks %q", want)
		}
	}
	if err := tt.Click(locales.PermissionPlan()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s, _ := m.Selected(); s.Permission != agent.PermissionPlan {
		t.Fatalf("permission = %q", s.Permission)
	}
}

func TestACodexSessionOffersNoPlan(t *testing.T) {
	opts := permissionOptions(agent.Codex)
	if len(opts) != 3 || opts[0].Value != string(agent.PermissionAsk) || opts[1].Detail != locales.PermissionEditCodex() ||
		opts[2].Label != locales.PermissionAuto() || opts[2].Detail != locales.PermissionAutoCodex() {
		t.Fatalf("options = %+v", opts)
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
