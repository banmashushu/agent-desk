package view

import (
	"slices"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// backgroundCore has a Claude agent under the Claude session whose turn is
// over while three of its tasks still run in the background.
func backgroundCore() *fakeCore {
	core := newFakeCore()
	return withSessions(core, agent.Snapshot{ID: "kid-bg", ParentID: "s-claude", Title: "Fix the review", Provider: agent.Claude,
		Status: agent.StatusDone, Background: []agent.BackgroundTask{
			{ID: "t1", Description: "Fix gitx rollback", Kind: "general-purpose", Status: "running", LastTool: "Bash", ToolUses: 7},
			{ID: "t2", Description: "Fix MCP form", Kind: "general-purpose", Status: "running"},
			{ID: "t3", Description: "Run the dev server", Kind: "shell", Status: "running"},
			{ID: "t4", Description: "Fix dictation", Kind: "general-purpose", Status: "completed", Summary: "2 fixes, tests pass"},
		}})
}

func withSessions(core *fakeCore, extra ...agent.Snapshot) *fakeCore {
	core.replace(append(core.Sessions(), extra...))
	return core
}

// TestWorkInTheBackgroundIsNotDone says an agent whose tasks run on is at
// work in the background, not done, and offers to stop it.
func TestWorkInTheBackgroundIsNotDone(t *testing.T) {
	core := backgroundCore()
	m := NewModel(core)
	m.Select("s-claude")
	tt := newTester(t, m)
	busy := locales.StatusBackground("3")
	for _, want := range []string{busy, locales.ChildTasksRunning("1")} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %q", want, strings.Join(tt.Texts(), " | "))
		}
	}
	clickLastNamed(t, tt, locales.ComposerStop()+" Fix the review")
	if got := core.control().interrupts; !slices.Equal(got, []string{"kid-bg"}) {
		t.Fatalf("interrupts = %v", got)
	}
}

// TestTheComposerStopsWorkInTheBackground offers the stop button in the
// session itself while its tasks run on.
func TestTheComposerStopsWorkInTheBackground(t *testing.T) {
	core := backgroundCore()
	m := NewModel(core)
	m.Select("kid-bg")
	tt := newTester(t, m)
	if err := tt.Click(locales.ComposerStop()); err != nil {
		t.Fatalf("no stop: %v", err)
	}
	if got := core.control().interrupts; !slices.Equal(got, []string{"kid-bg"}) {
		t.Fatalf("interrupts = %v", got)
	}
}

// TestTheRunningFilterKeepsWorkInTheBackground lists an agent whose tasks
// run on among those at work.
func TestTheRunningFilterKeepsWorkInTheBackground(t *testing.T) {
	m := NewModel(backgroundCore())
	m.sidebarFilter = filterRunning
	bg := m.core.Sessions()
	i := slices.IndexFunc(bg, func(s agent.Snapshot) bool { return s.ID == "kid-bg" })
	if !m.filterMatches(bg[i]) {
		t.Fatal("an agent at work in the background is not at work")
	}
}

// TestTheSessionListsItsBackgroundTasks shows each task the agent runs in
// the background, what it does and how far it got, and those that ended.
func TestTheSessionListsItsBackgroundTasks(t *testing.T) {
	m := NewModel(backgroundCore())
	m.Select("kid-bg")
	tt := newTester(t, m)
	for _, want := range []string{
		locales.BackgroundTasksTitle() + " · " + locales.ChildTasksRunning("3"),
		"Fix gitx rollback", "Bash", locales.TaskToolUses("7"), "Run the dev server",
		"Fix dictation", "2 fixes, tests pass", locales.StatusDone(),
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q: %q", want, strings.Join(tt.Texts(), " | "))
		}
	}
}

// TestThePinnedStripKeepsWorkInTheBackground pins an agent whose tasks
// run on among those at work, and counts it running.
func TestThePinnedStripKeepsWorkInTheBackground(t *testing.T) {
	m := NewModel(backgroundCore())
	if !slices.ContainsFunc(m.sidebarActiveSessions(), func(s agent.Snapshot) bool { return s.ID == "kid-bg" }) {
		t.Fatal("an agent at work in the background is not pinned")
	}
	if _, running := m.sidebarFilterCounts(); running != 2 { // the Codex task works too
		t.Fatalf("running = %d, want 2", running)
	}
}

func TestClickingBackgroundTaskOpensLiveSubagentInspector(t *testing.T) {
	core := backgroundCore()
	core.bgDetails = map[string]agent.BackgroundTaskDetail{
		"t4": {
			TaskID: "t4",
			Model:  "claude-opus-5-5",
			Prompt: "Fix the dictation race condition in module dictation",
			Items: []agent.Item{
				{ID: "tl1", Kind: agent.ItemTool, Title: "Bash: go test ./modules/dictation", Text: "PASS"},
				{ID: "hb1", Kind: agent.ItemAgent, Text: "Fixed the dictation mutex and added regression tests."},
			},
		},
	}
	m := NewModel(core)
	m.Select("kid-bg")
	tt := newTester(t, m)

	if err := tt.Click(locales.TaskInspect() + " Fix dictation"); err != nil {
		t.Fatalf("click background task: %v", err)
	}
	tt.Frame()
	if !m.bgTaskModal.open || m.bgTaskModal.taskID != "t4" {
		t.Fatalf("modal not opened: %+v", m.bgTaskModal)
	}
	for _, want := range []string{
		"claude-opus-5-5",
		"Fix the dictation race condition in module dictation",
		"Bash: go test ./modules/dictation",
		"Fixed the dictation mutex and added regression tests.",
	} {
		if !tt.HasText(want) {
			t.Errorf("inspector modal missing %q: %q", want, strings.Join(tt.Texts(), " | "))
		}
	}
}
