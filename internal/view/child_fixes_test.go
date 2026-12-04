package view

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// TestALongCommandLeavesItsButtonsInReach keeps the answers to a long
// command on screen: the command scrolls within its card.
func TestALongCommandLeavesItsButtonsInReach(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	long := "cat >> internal/gitx/checkpoint_test.go <<'EOF'\n" + strings.Repeat("\tif got != want { t.Fatal(got) }\n", 200) + "EOF"
	sessions[1] = sessions[1].WithStatus(agent.StatusWaiting, time.Time{}).WithApproval(agent.Approval{
		ID: "a1", Kind: agent.ApprovalCommand, Title: long, Options: []agent.Decision{agent.Allow, agent.Deny},
	})
	core.replace(sessions)
	m := NewModel(core)
	m.Select("s-codex")
	const height = 800
	tt := ui.NewTester(m.Root, 1280, height)
	tt.Frame()
	for _, label := range []string{locales.ApprovalAllow(), locales.ApprovalDeny()} {
		r, ok := tt.Find(label)
		if !ok || r.H <= 0 || r.Y < 0 || r.Y+r.H > height {
			t.Fatalf("%s at %+v (found %v), off a %dpx window", label, r, ok, height)
		}
	}
}

// TestTheSettingsChooseTheModelOfEachAgentsChildren offers each agent's
// models for the agents a session starts, and keeps the one picked.
func TestTheSettingsChooseTheModelOfEachAgentsChildren(t *testing.T) {
	r := newSettingsRig(t)
	r.core.models = modelCore().models
	tt := openSettingsPage(t, r)
	if err := tt.Click(locales.SettingsAgentsConfigure() + " Claude"); err != nil {
		t.Fatalf("expand Claude card: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.SettingsClaudeChildModel()) {
		t.Fatalf("missing %q in %q", locales.SettingsClaudeChildModel(), tt.Texts())
	}
	clickRole(t, tt, ui.RolePopUpButton, locales.SettingsClaudeChildModel())
	tt.Frame()
	if err := tt.Click("Sonnet"); err != nil {
		t.Fatalf("pick Sonnet: %v; texts = %q", err, tt.Texts())
	}
	tt.Frame()
	if got := r.store.Get().ChildModel(agent.Claude); got != "sonnet" {
		t.Fatalf("Claude's children run %q", got)
	}
}

// TestARefusedPermissionSaysWhy tells the user an agent's session cannot
// work more freely than its parent, and where to change it instead.
func TestARefusedPermissionSaysWhy(t *testing.T) {
	core := newFakeCore()
	core.failControls(app.ErrFreerThanParent)
	m := NewModel(core)
	m.Select("s-codex")
	tt := newTester(t, m)
	s, _ := m.Selected()
	m.slashPermission(agent.PermissionAuto)(s, "")
	tt.Frame()
	if !tt.HasText(locales.PermissionFreerThanParent()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}

// TestASessionHeldElsewhereIsExplained shows the note that another client
// holds the session.
func TestASessionHeldElsewhereIsExplained(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[1] = sessions[1].WithItem(agent.Item{ID: "n1", Kind: agent.ItemNote, Code: agent.NoteHeldElsewhere})
	core.replace(sessions)
	m := NewModel(core)
	m.Select("s-codex")
	tt := newTester(t, m)
	if !tt.HasText(locales.NoteHeldElsewhere()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}
