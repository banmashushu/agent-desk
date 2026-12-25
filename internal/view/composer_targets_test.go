package view

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func handOffs(core *fakeCore) []handOff {
	core.mu.Lock()
	defer core.mu.Unlock()
	return slices.Clone(core.handed)
}

func completionKeys(t *testing.T, m *Model, id string) []string {
	t.Helper()
	s, ok := m.session(id)
	if !ok {
		t.Fatalf("no session %s", id)
	}
	ac, open := m.activeCompletion(s, *m.draft(id))
	if !open {
		t.Fatalf("no completion open for %q", *m.draft(id))
	}
	keys := make([]string, len(ac.items))
	for i, it := range ac.items {
		keys[i] = it.key
	}
	return keys
}

// TestAtListsAgentsBeforeFiles offers the agents to hand a task to first:
// @ names who takes it, and files follow as before.
func TestAtListsAgentsBeforeFiles(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/repo"
	core.replace(sessions)
	m := NewModel(core)
	m.listFiles = func(string) []string { return []string{"codex_notes.md", "main.go"} }
	tt := newTester(t, m)

	typeInComposer(t, tt, "fix the login @")
	tt.Advance(time.Second)
	keys := completionKeys(t, m, "s-claude")
	want := []string{"agent:codex", "agent:claude", "agent:all", "agent:auto"}
	if len(keys) < 5 || !slices.Equal(keys[:4], want) || keys[4] != "@codex_notes.md" {
		t.Fatalf("@ items = %v", keys)
	}

	tt.Type("co")
	tt.Frame()
	if keys := completionKeys(t, m, "s-claude"); keys[0] != "agent:codex" || slices.Contains(keys, "agent:claude") {
		t.Fatalf("@co items = %v", keys)
	}
}

// TestPickingAnAgentTagsTheMessageAndSendingHandsItOn turns the picked
// agent into a tag, not text, and sends the message to it as a task.
func TestPickingAnAgentTagsTheMessageAndSendingHandsItOn(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	typeInComposer(t, tt, "fix the login bug @co")
	tt.Advance(time.Second)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := *m.draft("s-claude"); got != "fix the login bug " {
		t.Fatalf("draft after picking = %q", got)
	}
	if !tt.HasText(locales.DelegateTo("Codex")) {
		t.Fatalf("no Codex tag; texts = %q", tt.Texts())
	}

	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	handed := handOffs(core)
	if len(handed) != 1 || !slices.Equal(handed[0].providers, []agent.Provider{agent.Codex}) || handed[0].task != "fix the login bug" {
		t.Fatalf("handed = %+v", handed)
	}
	if len(core.sentMessages()) != 0 || *m.draft("s-claude") != "" || len(m.composerTargets["s-claude"].agents) != 0 {
		t.Fatalf("sent=%v draft=%q targets=%+v", core.sentMessages(), *m.draft("s-claude"), m.composerTargets["s-claude"])
	}
}

// TestTwoAgentTagsHandTheTaskToBoth compares two agents on one task.
func TestTwoAgentTagsHandTheTaskToBoth(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	typeInComposer(t, tt, "compare approaches @co")
	tt.Advance(time.Second)
	tt.Key(0, ui.KeyEnter)
	tt.Type("@cl")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if err := tt.Click(locales.ComposerSend()); err == nil {
		t.Fatal("the send button should say whom it hands the task to")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	handed := handOffs(core)
	if len(handed) != 1 || !slices.Equal(handed[0].providers, []agent.Provider{agent.Codex, agent.Claude}) {
		t.Fatalf("handed = %+v", handed)
	}
}

// TestRemovingAnAgentTagSendsToTheSessionAgain lets the user change their
// mind: without the tag the message goes to the session's own agent.
func TestRemovingAnAgentTagSendsToTheSessionAgain(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	typeInComposer(t, tt, "explain this @co")
	tt.Advance(time.Second)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if err := tt.Click(locales.AttachRemove(locales.DelegateTo("Codex"))); err != nil {
		t.Fatalf("remove the tag: %v", err)
	}
	tt.Frame()
	typeInComposer(t, tt, "")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(handOffs(core)) != 0 || len(core.sentMessages()) != 1 {
		t.Fatalf("handed=%+v sent=%v", handOffs(core), core.sentMessages())
	}
}

// TestSlashListsWorkflowsAndOneWrapsTheNextMessage puts the DAG workflows in /
// TestSlashListsWorkflowsAndOneWrapsTheNextMessage verifies /workflow picks
// a workflow target and launches a headless workflow run with the next message.
func TestSlashListsWorkflowsAndOneWrapsTheNextMessage(t *testing.T) {
	r := workflowsRig(t)
	m := r.m
	var started wfengine.RunRequest
	m.settings.hooks.WorkflowsRun.Start = func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
		started = req
		return wfengine.RunRecord{ID: "run-slash-1", WorkflowID: req.Graph.ID, WorkflowName: req.Graph.Name, Task: req.Task, Status: wfengine.RunRunning, Graph: req.Graph}, nil
	}
	tt := newTester(t, m)

	typeInComposer(t, tt, "/dev-loop")
	tt.Advance(time.Second)
	if keys := completionKeys(t, m, "s-claude"); len(keys) != 1 || keys[0] != "workflow:builtin:dev-loop" {
		t.Fatalf("/dev-loop items = %v", keys)
	}
	// A workflow is offered, not picked, until the user moves onto it.
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if *m.draft("s-claude") != "" || m.composerTargets["s-claude"].workflow != "builtin:dev-loop" {
		t.Fatalf("draft=%q targets=%+v", *m.draft("s-claude"), m.composerTargets["s-claude"])
	}

	tt.Type("add tests for the parser")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !m.wfCanvas.open || started.Graph.ID != "builtin:dev-loop" || started.Task != "add tests for the parser" {
		t.Fatalf("started = (open=%v id=%q task=%q), want builtin:dev-loop with task", m.wfCanvas.open, started.Graph.ID, started.Task)
	}
	if m.composerTargets["s-claude"].workflow != "" {
		t.Fatal("the workflow tag should go once used")
	}
}

// TestAWorkflowAndAgentTagsDoNotMix keeps one target: picking a workflow
// drops the agent tags, and picking an agent drops the workflow.
func TestAWorkflowAndAgentTagsDoNotMix(t *testing.T) {
	m := NewModel(newFakeCore())
	m.addAgentTargets("s-claude", agent.Codex)
	m.setWorkflowTarget("s-claude", "compare")
	if tg := m.composerTargets["s-claude"]; len(tg.agents) != 0 || tg.workflow != "compare" {
		t.Fatalf("after workflow: %+v", tg)
	}
	m.addAgentTargets("s-claude", agent.Claude)
	if tg := m.composerTargets["s-claude"]; tg.workflow != "" || !slices.Equal(tg.agents, []agent.Provider{agent.Claude}) {
		t.Fatalf("after agent: %+v", tg)
	}
}
