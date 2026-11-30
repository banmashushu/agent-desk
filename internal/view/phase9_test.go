package view

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestSplitViewComparisonAndQuickJumpShortcuts(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Items = []agent.Item{{ID: "a1", Kind: agent.ItemAgent, Text: "Left pane reply"}}
	sessions[1].Items = []agent.Item{{ID: "b1", Kind: agent.ItemAgent, Text: "Right pane reply"}}
	core.replace(sessions)

	m := NewModel(core)
	tt := ui.NewTester(m.Root, 1440, 900)

	// ToggleSplit opens the second session side by side with the primary session.
	m.ToggleSplit()
	tt.Frame()
	if m.splitID != sessions[1].ID {
		t.Fatalf("splitID = %q, want %q", m.splitID, sessions[1].ID)
	}
	if !tt.HasText("Left pane reply") || !tt.HasText("Right pane reply") {
		t.Fatalf("split view missing both transcripts; texts = %q", tt.Texts())
	}

	// Swap exchanges primary and split panes.
	if err := tt.Click(locales.SplitSwap()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.selected != sessions[1].ID || m.splitID != sessions[0].ID {
		t.Fatalf("after swap: selected=%q splitID=%q", m.selected, m.splitID)
	}

	// Close split collapses back to single pane.
	if err := tt.Click(locales.SplitClose()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.splitID != "" {
		t.Fatalf("expected split closed, got %q", m.splitID)
	}

	// SelectIndex (Cmd+1 / Cmd+2) jumps directly to visible sidebar rows.
	m.SelectIndex(0)
	if m.selected != sessions[0].ID {
		t.Fatalf("SelectIndex(0) = %q, want %q", m.selected, sessions[0].ID)
	}
	m.SelectIndex(1)
	if m.selected != sessions[1].ID {
		t.Fatalf("SelectIndex(1) = %q, want %q", m.selected, sessions[1].ID)
	}
}
