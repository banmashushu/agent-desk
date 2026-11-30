package view

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// TestCommentsThatFailedToLoadAreNotNone tells a failed read from a PR
// with no comments, and reads them again on Retry.
func TestCommentsThatFailedToLoadAreNotNone(t *testing.T) {
	core := newFakeCore()
	core.ghPR = gitx.PRContext{Number: 7, Title: "Fix", CommentsFailed: true}
	m := NewModel(core)
	tt := newTester(t, m)
	m.OpenGitHub()
	m.github.tab = 1
	tt.Frame()
	tt.Advance(time.Second)
	if !shows(tt, locales.GhCommentsLoadFailed()) || shows(tt, locales.GhNoPRComments()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
	core.mu.Lock()
	core.ghPR = gitx.PRContext{Number: 7, Title: "Fix", ReviewComments: []gitx.PRReviewComment{{ID: 1, Path: "a.go", Line: 3, Body: "nil check?"}}}
	core.mu.Unlock()
	if err := tt.Click(locales.GhRetry()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !tt.HasText("nil check?") || shows(tt, locales.GhCommentsLoadFailed()) {
		t.Fatalf("after retry = %q", tt.Texts())
	}
}

// forkRefusingCore is the fake core whose agents cannot fork.
type forkRefusingCore struct{ *fakeCore }

func (forkRefusingCore) Fork(string) (string, error) { return "", app.ErrCannotFork }

func TestAForkTheAgentCannotMakeSaysWhy(t *testing.T) {
	m := NewModel(forkRefusingCore{newFakeCore()})
	s, _ := m.Selected()
	m.forkSession(s)
	if len(m.toasts) != 1 || m.toasts[0].Title != locales.ForkFailed() || m.toasts[0].Description != locales.ForkUnsupported() {
		t.Fatalf("toasts = %+v", m.toasts)
	}
}

// TestPickingAWinnerStopsTheRest stops a competitor still at work, rather
// than leaving it to go on changing the folder.
func TestPickingAWinnerStopsTheRest(t *testing.T) {
	core := newFakeCore() // s-claude done, s-codex working
	sessions := core.Sessions()
	core.replace(append(sessions, agent.Snapshot{ID: "s-late", Provider: agent.Antigravity, Status: agent.StatusDone}))
	m := NewModel(core)
	m.arena.runs = []arenaRun{{agent.Claude, "s-claude"}, {agent.Codex, "s-codex"}, {agent.Antigravity, "s-late"}}
	m.pickArenaWinner(m.arena.runs[0])
	if got := core.ctl.interrupts; len(got) != 1 || got[0] != "s-codex" {
		t.Fatalf("interrupts = %v", got)
	}
	if _, ok := m.session("s-late"); ok {
		t.Fatal("the finished loser was not archived")
	}
}
