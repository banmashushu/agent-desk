package view

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestPhase13GitHubIssuesAndPRReviewComments(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/src/shop"
	core.replace(sessions)
	core.ghIssues = []gitx.GitHubIssue{
		{
			Number: 101,
			Title:  "Fix race in token refresh",
			Body:   "Concurrent calls refresh twice.",
			URL:    "https://github.com/org/shop/issues/101",
			Author: "alice",
			Labels: []string{"bug"},
		},
	}
	core.ghPR = gitx.PRContext{
		Number:  42,
		Title:   "Add caching layer",
		URL:     "https://github.com/org/shop/pull/42",
		BaseRef: "main",
		HeadRef: "feat/cache",
		ReviewComments: []gitx.PRReviewComment{
			{ID: 1, Path: "cache.go", Line: 28, Author: "bob", Body: "Use RWMutex here", DiffHunk: "@@ -25,4 +25,5 @@\n+mu sync.Mutex"},
			{ID: 2, Path: "cache_test.go", Line: 12, Author: "bob", Body: "Add concurrent test"},
		},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)

	// Open GitHub modal from Changes panel button.
	if err := tt.Click(locales.GhOpen()); err != nil {
		t.Fatalf("open github modal: %v", err)
	}
	tt.Frame()
	if !m.github.open || !tt.HasText("Fix race in token refresh") {
		t.Fatalf("github issues missing: open=%v texts=%q", m.github.open, tt.Texts())
	}

	// Click "Fix in Worktree #101" -> creates a worktree session and sends issue prompt.
	if err := tt.Click(locales.GhFixInWorktree() + " #101"); err != nil {
		t.Fatalf("click fix in worktree: %v", err)
	}
	tt.Frame()
	if len(core.requests) != 1 || !core.requests[0].Worktree {
		t.Fatalf("expected worktree session request, got %+v", core.requests)
	}
	sent := core.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].text, "Fixes #101") || !strings.Contains(sent[0].text, "Concurrent calls refresh twice.") {
		t.Fatalf("issue prompt sent = %+v", sent)
	}

	// Re-open GitHub modal, switch to PR Review Comments tab, send 2 comments to current session.
	m.OpenGitHub()
	m.github.tab = 1
	tt.Frame()
	if !tt.HasText("Use RWMutex here") || !tt.HasText("Add concurrent test") {
		t.Fatalf("PR review comments missing: %q", tt.Texts())
	}
	if err := tt.Click(locales.GhFixSelectedComments("2")); err != nil {
		t.Fatalf("send PR comments: %v", err)
	}
	tt.Frame()
	sent2 := core.sentMessages()
	if len(sent2) != 2 || !strings.Contains(sent2[1].text, "cache.go:28") || !strings.Contains(sent2[1].text, "Use RWMutex here") {
		t.Fatalf("PR comments prompt = %+v", sent2)
	}
}

func TestPhase13ArenaMultiEngineParallelRaceAndPickWinner(t *testing.T) {
	core := newFakeCore()
	core.providers = []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
	sessions := core.Sessions()
	sessions[0].Cwd = "/src/shop"
	core.replace(sessions)

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)

	// Open Arena from title bar button.
	if err := tt.Click(locales.ArenaOpen()); err != nil {
		t.Fatalf("open arena: %v", err)
	}
	tt.Frame()
	if !m.arena.open || len(m.arena.runs) != 0 {
		t.Fatalf("arena setup not open: %+v", m.arena)
	}

	m.arena.prompt = "Optimize SQL query planner"
	tt.Frame()
	if err := tt.Click(locales.ArenaStart()); err != nil {
		t.Fatalf("start arena: %v", err)
	}
	tt.Frame()
	if len(m.arena.runs) != 3 || len(core.requests) != 3 {
		t.Fatalf("expected 3 parallel runs, got runs=%+v reqs=%+v", m.arena.runs, core.requests)
	}
	for _, req := range core.requests {
		if !req.Worktree {
			t.Fatalf("expected isolated worktree for arena run: %+v", req)
		}
	}

	// Pick Antigravity (3rd run) as winner -> archives the other 2 runs & selects winner.
	winner := m.arena.runs[2]
	if err := tt.Click(locales.ArenaPickWinner() + " " + winner.sessionID); err != nil {
		t.Fatalf("pick winner: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	if m.arena.open || m.selected != winner.sessionID {
		t.Fatalf("after picking winner: open=%v selected=%q want=%q", m.arena.open, m.selected, winner.sessionID)
	}
	if len(core.ArchivedSessions()) != 2 {
		t.Fatalf("expected 2 non-winning sessions archived, got %+v", core.ArchivedSessions())
	}
}
