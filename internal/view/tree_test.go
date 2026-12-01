package view

import (
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestChildrenFollowTheirParent(t *testing.T) {
	in := []agent.Snapshot{
		{ID: "grandchild", ParentID: "child"},
		{ID: "b"},
		{ID: "child", ParentID: "a"},
		{ID: "a"},
		{ID: "orphan", ParentID: "gone"},
	}
	rows := treeRows(in)
	got := make([]string, len(rows))
	for i, r := range rows {
		got[i] = r.ID
	}
	want := []string{"b", "a", "child", "grandchild", "orphan"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	if rows[2].depth != 1 || rows[3].depth != 2 || rows[4].depth != 0 {
		t.Fatalf("depths = %+v", rows)
	}
}

func TestOrchestrationShowsInTheTranscriptAndSidebar(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	child := agent.Snapshot{ID: "kid", Title: "parser tests", Provider: agent.Codex, ParentID: "s-claude", Status: agent.StatusWorking, Permission: agent.PermissionAsk}
	child = child.WithItem(agent.Item{ID: "n1", Kind: agent.ItemNote, Code: agent.NoteTask, Text: "add tests for the parser"})
	sessions[0] = sessions[0].WithItem(agent.Item{ID: "n2", Kind: agent.ItemNote, Code: agent.NoteChildResult, Title: "parser tests", Text: "12 tests added"})
	core.replace(append(sessions, child))
	m := NewModel(core)
	tt := newTester(t, m)
	for _, want := range []string{locales.NoteChildResult(), "parser tests", "12 tests added"} {
		if !tt.HasText(want) {
			t.Errorf("parent transcript lacks %q: %q", want, tt.Texts())
		}
	}
	m.Select("kid")
	tt.Frame()
	for _, want := range []string{locales.NoteTask(), "add tests for the parser", locales.SessionChild()} {
		if !tt.HasText(want) {
			t.Errorf("child lacks %q: %q", want, tt.Texts())
		}
	}
	if err := tt.Click(locales.ComposerSessionSettings()); err != nil {
		t.Fatalf("open child settings popover: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.PermissionAsk()) {
		t.Errorf("child settings popover lacks %q: %q", locales.PermissionAsk(), tt.Texts())
	}
	if rows := treeRows(m.Sessions()); rows[1].ID != "kid" {
		t.Fatalf("the child is listed under its parent: %+v", rows)
	}
}

func TestACycleOfParentsStillShows(t *testing.T) {
	rows := treeRows([]agent.Snapshot{{ID: "x", ParentID: "y"}, {ID: "y", ParentID: "x"}, {ID: "z"}})
	if len(rows) != 3 {
		t.Fatalf("rows = %+v", rows)
	}
}
