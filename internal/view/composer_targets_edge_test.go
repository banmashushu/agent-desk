package view

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
)

// TestATagLetsTheComposersOwnCommandsRun runs a command of the composer's
// own as ever: a tag is for the next message, not for /rename or /stop.
func TestATagLetsTheComposersOwnCommandsRun(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	m.addAgentTargets("s-claude", agent.Codex)
	typeInComposer(t, tt, "/rename Better title")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	s, _ := m.session("s-claude")
	if len(handOffs(core)) != 0 || s.Title != "Better title" {
		t.Fatalf("handed=%+v title=%q", handOffs(core), s.Title)
	}
	if !slices.Equal(m.composerTargets["s-claude"].agents, []agent.Provider{agent.Codex}) {
		t.Fatalf("the tag should stay for the next message: %+v", m.composerTargets["s-claude"])
	}
}

// TestAnAgentsOwnCommandIsNotTakenByAWorkflow sends a command the app does
// not know, as Codex's /review, to the agent as typed: a workflow whose
// name it happens to match is offered, not picked, until the user moves
// onto it.
func TestAnAgentsOwnCommandIsNotTakenByAWorkflow(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	typeInComposer(t, tt, "/review")
	tt.Advance(time.Second)
	if keys := completionKeys(t, m, "s-claude"); !slices.Contains(keys, "workflow:builtin:dev-loop") {
		t.Fatalf("/review items = %v", keys)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if sent := core.sentMessages(); len(sent) != 1 || sent[0].text != "/review" {
		t.Fatalf("sent = %+v", sent)
	}
	if tg := m.composerTargets["s-claude"]; tg.workflow != "" {
		t.Fatalf("a workflow took the command: %+v", tg)
	}

	typeInComposer(t, tt, "/review")
	tt.Advance(time.Second)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if tg := m.composerTargets["s-claude"]; tg.workflow != "builtin:dev-loop" || *m.draft("s-claude") != "" {
		t.Fatalf("moving onto the workflow should pick it: %+v draft=%q", tg, *m.draft("s-claude"))
	}
}

// pendingModel runs a model whose background work waits for the test.
func pendingModel(core *fakeCore) (*Model, *[]func()) {
	m := NewModel(core)
	var pending []func()
	m.background = func(f func()) { pending = append(pending, f) }
	m.post = func(f func()) { f() }
	return m, &pending
}

// TestAFailedHandOffGivesBackTheTagsTextAndFiles clears the tags as the
// message goes, so the next one is not held, and puts the message back as
// it was if no agent took it: its text, its files and its tags.
func TestAFailedHandOffGivesBackTheTagsTextAndFiles(t *testing.T) {
	spec := filepath.Join(t.TempDir(), "spec.md")
	core := newFakeCore()
	m, pending := pendingModel(core)
	m.attach("s-claude", []string{spec})
	m.addAgentTargets("s-claude", agent.Codex)
	*m.draft("s-claude") = "write the parser"
	if err := m.sendComposed("s-claude"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.composerTargets["s-claude"]; ok || *m.draft("s-claude") != "" {
		t.Fatalf("not cleared as sent: %+v draft=%q", m.composerTargets["s-claude"], *m.draft("s-claude"))
	}
	core.mu.Lock()
	core.delegateErr = errors.New("no worktree")
	core.mu.Unlock()
	(*pending)[0]()
	if !slices.Equal(m.composerTargets["s-claude"].agents, []agent.Provider{agent.Codex}) {
		t.Fatalf("tags not given back: %+v", m.composerTargets["s-claude"])
	}
	if *m.draft("s-claude") != "write the parser" || !slices.Equal(m.attached["s-claude"], []string{spec}) {
		t.Fatalf("draft=%q files=%v", *m.draft("s-claude"), m.attached["s-claude"])
	}
}

// TestTagsPickedDuringAHandOffStay keeps what the user tagged while the
// last task was still being handed on, and says why it waits.
func TestTagsPickedDuringAHandOffStay(t *testing.T) {
	core := newFakeCore()
	m, pending := pendingModel(core)
	m.addAgentTargets("s-claude", agent.Codex)
	*m.draft("s-claude") = "first task"
	if err := m.sendComposed("s-claude"); err != nil {
		t.Fatal(err)
	}
	m.addAgentTargets("s-claude", agent.Claude)
	*m.draft("s-claude") = "second task"
	if err := m.sendComposed("s-claude"); err != nil {
		t.Fatal(err)
	}
	if *m.draft("s-claude") != "second task" || len(m.toasts) == 0 {
		t.Fatalf("the second task should wait with a word why: draft=%q toasts=%+v", *m.draft("s-claude"), m.toasts)
	}
	(*pending)[0]()
	if !slices.Equal(m.composerTargets["s-claude"].agents, []agent.Provider{agent.Claude}) {
		t.Fatalf("the first hand-off took the new tags: %+v", m.composerTargets["s-claude"])
	}
}

// TestAtAllNeedsMoreThanOneLetter keeps a quick "@a" from tagging every
// agent: handing a task to all of them starts a session for each.
func TestAtAllNeedsMoreThanOneLetter(t *testing.T) {
	m := NewModel(newFakeCore())
	keys := func(q string) []string {
		var out []string
		for _, it := range m.agentCompletions(q) {
			out = append(out, it.key)
		}
		return out
	}
	if slices.Contains(keys("a"), "agent:all") || !slices.Contains(keys("al"), "agent:all") || !slices.Contains(keys(""), "agent:all") {
		t.Fatalf("@a=%v @al=%v @=%v", keys("a"), keys("al"), keys(""))
	}
}
