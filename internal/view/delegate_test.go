package view

import (
	"fmt"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

func TestTheComposerHandsATaskToBothAgents(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	typeInComposer(t, tt, "Compare two parsers")
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.DelegateBoth()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if len(core.handed) != 1 || core.handed[0].parent != "s-claude" || len(core.handed[0].providers) != 2 || core.handed[0].task != "Compare two parsers" {
		t.Fatalf("handed = %+v", core.handed)
	}
	if *m.draft("s-claude") != "" || !tt.HasText(locales.Delegated("Codex · Claude")) {
		t.Fatalf("draft %q, texts %q", *m.draft("s-claude"), tt.Texts())
	}
	if len(children(m.sessions, "s-claude")) != 2 {
		t.Fatal("the children do not show under the session")
	}
}

func TestAnEmptyDraftHandsNothingOn(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	_ = tt.Click(locales.DelegateBoth())
	tt.Advance(time.Second)
	if len(core.handed) != 0 {
		t.Fatal("hand-off ran with an empty draft")
	}
}

func TestAHandOffRunsOffTheMainThreadAndSaysWhyItFailed(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	var jobs, posted []func()
	m.background = func(f func()) { jobs = append(jobs, f) }
	m.post = func(f func()) { posted = append(posted, f) }
	*m.draft("s-claude") = "deep work"
	s, _ := m.Selected()
	m.delegate(s, []agent.Provider{agent.Codex})
	if len(jobs) != 1 || !m.delegating["s-claude"] || len(core.handed) != 0 {
		t.Fatal("the hand-off ran on the main thread")
	}
	if *m.draft("s-claude") != "" {
		t.Fatal("the draft stays sendable while it is handed on")
	}
	core.delegateErr = fmt.Errorf("codex: %w", app.ErrTooDeep)
	jobs[0]()
	posted[0]()
	if m.delegating["s-claude"] || *m.draft("s-claude") != "deep work" {
		t.Fatalf("delegating %v, draft %q", m.delegating, *m.draft("s-claude"))
	}
	if len(m.toasts) != 1 || m.toasts[0].Description != locales.DelegateTooDeep() {
		t.Fatalf("toasts = %+v", m.toasts)
	}
	if delegateProblem(app.ErrTooMany) != locales.DelegateTooMany() || delegateProblem(app.ErrOutOfTime) != locales.DelegateOutOfTime() {
		t.Fatal("problems are not worded")
	}
}

func TestAHandOffNoteLinksToItsAgent(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Items = append(sessions[0].Items, agent.Item{ID: "d", Kind: agent.ItemNote, Code: agent.NoteDelegated, Title: "codex", Text: "write tests", Ref: "kid"})
	core.replace(append(sessions, agent.Snapshot{ID: "kid", ParentID: "s-claude", Title: "Write the tests", Provider: agent.Codex}))
	m := NewModel(core)
	tt := newTester(t, m)
	if !tt.HasText(locales.NoteDelegated("Codex")) || !tt.HasText("write tests") {
		t.Fatalf("texts %q", tt.Texts())
	}
	clickLastNamed(t, tt, "Write the tests")
	if m.selected != "kid" {
		t.Fatalf("selected %q", m.selected)
	}
}

func TestADraftTypedDuringAFailedHandOffStays(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	var jobs, posted []func()
	m.background = func(f func()) { jobs = append(jobs, f) }
	m.post = func(f func()) { posted = append(posted, f) }
	*m.draft("s-claude") = "the task"
	s, _ := m.Selected()
	m.delegate(s, []agent.Provider{agent.Codex})
	*m.draft("s-claude") = "something new"
	core.delegateErr = app.ErrTooMany
	jobs[0]()
	posted[0]()
	if *m.draft("s-claude") != "something new" {
		t.Fatalf("draft = %q", *m.draft("s-claude"))
	}
}
