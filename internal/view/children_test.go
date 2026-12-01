package view

import (
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// parentCore has the Claude session with two agents under it: one at work
// on a tool, one waiting for the user.
func parentCore() *fakeCore {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Items = append(sessions[0].Items, agent.Item{ID: "r", Kind: agent.ItemNote, Code: agent.NoteChildResult,
		Title: "Write parser tests", Text: "12 tests added", Ref: "kid-1"})
	live := agent.Item{ID: "l", Kind: agent.ItemTool, Title: "go test ./parser/...\nmore"}
	core.replace(append(sessions,
		agent.Snapshot{ID: "kid-1", ParentID: "s-claude", Title: "Write parser tests", Provider: agent.Codex, Status: agent.StatusWorking, Live: &live},
		agent.Snapshot{ID: "kid-2", ParentID: "s-claude", Title: "Update docs", Provider: agent.Claude, Status: agent.StatusWaiting,
			Approvals: []agent.Approval{{ID: "a", Title: "edit README.md", Options: []agent.Decision{agent.Allow}}}},
	))
	return core
}

func TestTheParentShowsWhatItsAgentsDo(t *testing.T) {
	core := parentCore()
	m := NewModel(core)
	tt := newTester(t, m)
	for _, want := range []string{
		locales.ChildTasks() + " · 2 · " + locales.ChildTasksRunning("2"),
		"Codex · go test ./parser/...", "Claude · edit README.md", locales.ChildWaiting("1"),
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q: %q", want, strings.Join(tt.Texts(), " | "))
		}
	}
	clickLastNamed(t, tt, locales.ComposerStop()+" Update docs")
	if got := core.control().interrupts; len(got) != 1 || got[0] != "kid-2" {
		t.Fatalf("interrupts = %v", got)
	}
	if m.selected != "s-claude" {
		t.Fatalf("stopping an agent also opened it: %q", m.selected)
	}
	if err := tt.Click(locales.ChildOpen() + " Write parser tests"); err != nil {
		t.Fatal(err)
	}
	if m.selected != "kid-1" {
		t.Fatalf("selected %q", m.selected)
	}
}

func TestTheStripFoldsAndResultsLinkToTheirAgent(t *testing.T) {
	m := NewModel(parentCore())
	tt := newTester(t, m)
	if err := tt.Click(locales.ChildTasks() + " · 2 · " + locales.ChildTasksRunning("2")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if tt.HasText("Codex · go test ./parser/...") || !m.foldedChildren["s-claude"] {
		t.Fatal("the strip did not fold")
	}
	links := named(tt, "Write parser tests")
	if len(links) == 0 {
		t.Fatal("the result names its agent")
	}
	clickLastNamed(t, tt, "Write parser tests")
	if m.selected != "kid-1" {
		t.Fatalf("the result's link opened %q", m.selected)
	}
}

func TestCompletedChildCanBeContinuedOrArchivedFromParentStrip(t *testing.T) {
	core := newFakeCore()
	core.replace(append(core.Sessions(),
		agent.Snapshot{ID: "kid-done", ParentID: "s-claude", Title: "Review fixes", Provider: agent.Claude, Status: agent.StatusDone},
	))
	m := NewModel(core)
	tt := newTester(t, m)
	// Clicking "continue" opens the child session and focuses its composer.
	if err := tt.Click(locales.ChildContinue() + " Review fixes"); err != nil {
		t.Fatalf("click continue: %v", err)
	}
	if m.selected != "kid-done" {
		t.Fatalf("selected = %q, want kid-done", m.selected)
	}
	// Clicking the child header badge returns to the parent session.
	tt.Frame()
	if err := tt.Click(locales.ChildBackToParent()); err != nil {
		t.Fatalf("click back to parent: %v", err)
	}
	if m.selected != "s-claude" {
		t.Fatalf("back to parent selected = %q, want s-claude", m.selected)
	}
	// Clicking "archive" removes the completed child while keeping the parent active.
	tt.Frame()
	if err := tt.Click(locales.ChildArchive() + " Review fixes"); err != nil {
		t.Fatalf("click archive child: %v", err)
	}
	tt.Frame()
	if inSnapshotList(core.Sessions(), "kid-done") || !inSnapshotList(core.ArchivedSessions(), "kid-done") {
		t.Fatalf("child not archived: sessions=%+v archived=%+v", core.Sessions(), core.ArchivedSessions())
	}
	if m.selected != "s-claude" {
		t.Fatalf("parent should remain selected, got %q", m.selected)
	}
}

func TestArchiveAllDoneChildrenButton(t *testing.T) {
	core := newFakeCore()
	core.replace(append(core.Sessions(),
		agent.Snapshot{ID: "kid-1", ParentID: "s-claude", Title: "Done 1", Provider: agent.Claude, Status: agent.StatusDone},
		agent.Snapshot{ID: "kid-2", ParentID: "s-claude", Title: "Done 2", Provider: agent.Codex, Status: agent.StatusDone},
		agent.Snapshot{ID: "kid-3", ParentID: "s-claude", Title: "Busy 3", Provider: agent.Codex, Status: agent.StatusWorking},
	))
	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.ChildArchiveDone("2")); err != nil {
		t.Fatalf("click archive done: %v", err)
	}
	tt.Frame()
	if inSnapshotList(core.Sessions(), "kid-1") || inSnapshotList(core.Sessions(), "kid-2") {
		t.Fatalf("done children should be archived: %+v", core.Sessions())
	}
	if !inSnapshotList(core.Sessions(), "kid-3") {
		t.Fatalf("working child should remain active: %+v", core.Sessions())
	}
}

func TestActivitySaysWhatASessionDoesNow(t *testing.T) {
	cases := []struct {
		s    agent.Snapshot
		want string
	}{
		{agent.Snapshot{Status: agent.StatusWorking}, locales.ChildStarting()},
		{agent.Snapshot{Status: agent.StatusDone, Items: []agent.Item{{Kind: agent.ItemAgent, Text: "Done.\nDetails"}, {Kind: agent.ItemNote}}}, "Done."},
		{agent.Snapshot{Status: agent.StatusIdle}, locales.StatusIdle()},
		{agent.Snapshot{Status: agent.StatusWorking, Live: &agent.Item{Kind: agent.ItemAgent, Text: strings.Repeat("x", 200)}}, strings.Repeat("x", maxActivity) + "…"},
	}
	for _, c := range cases {
		if got := activity(c.s); got != c.want {
			t.Errorf("activity = %q, want %q", got, c.want)
		}
	}
}
