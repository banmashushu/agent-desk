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
