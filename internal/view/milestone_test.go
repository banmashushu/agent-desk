package view

import (
	"slices"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestQuoteReplyAndPreviousSessionToggle(t *testing.T) {
	core := newFakeCore()
	ss := core.Sessions()
	ss[0].Items = append(ss[0].Items, agent.Item{ID: "a-quote", Kind: agent.ItemAgent, Text: "Line one\nLine two"})
	core.replace(ss)

	m := NewModel(core)
	tt := newTester(t, m)

	// Quote reply inserts blockquote into composer.
	if err := tt.Click(locales.ReplyQuote() + " a-quote"); err != nil {
		t.Fatalf("click quote reply: %v", err)
	}
	if !strings.HasPrefix(*m.draft("s-claude"), "> Line one\n> Line two") {
		t.Fatalf("draft=%q", *m.draft("s-claude"))
	}

	// Switching sessions records prevSelected and Ctrl+Tab toggles back.
	m.Select("s-codex")
	if m.selected != "s-codex" || m.prevSelected != "s-claude" {
		t.Fatalf("selected=%q prev=%q", m.selected, m.prevSelected)
	}
	m.SelectPreviousSession()
	if m.selected != "s-claude" || m.prevSelected != "s-codex" {
		t.Fatalf("after toggle: selected=%q prev=%q", m.selected, m.prevSelected)
	}
}

func TestCrossEngineReviewAndHunkRevert(t *testing.T) {
	core := newFakeCore()
	patch := "diff --git a/foo.go b/foo.go\n--- a/foo.go\n+++ b/foo.go\n@@ -1,3 +1,3 @@\n line1\n-old\n+new\n line3\n"
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "foo.go", Status: "modified", Added: 1, Deleted: 1}},
				Patch: patch,
			},
		},
	}

	m := NewModel(core)
	tt := newTester(t, m)

	// Launch cross-engine review to Codex.
	m.launchCrossEngineReview(core.Sessions()[0], agent.Codex, core.changes["s-claude"].Changes.Files)
	if len(core.handed) != 1 || !slices.Equal(core.handed[0].providers, []agent.Provider{agent.Codex}) {
		t.Fatalf("cross review delegation = %+v", core.handed)
	}
	if !strings.Contains(core.handed[0].task, "foo.go") {
		t.Fatalf("review prompt missing file list: %q", core.handed[0].task)
	}

	// Open diff modal in unified mode and click Revert Hunk.
	m.diffUnified = true
	m.openDiffModal(core.changes["s-claude"].Changes.Files)
	tt.Frame()
	if err := tt.Click(locales.DiffRevertHunk()); err != nil {
		t.Fatalf("click revert hunk: %v", err)
	}
	if !slices.Contains(core.reverted, "s-claude:hunk") {
		t.Fatalf("reverted = %v, want s-claude:hunk", core.reverted)
	}
}
