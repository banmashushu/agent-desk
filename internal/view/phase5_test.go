package view

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestChangesRevertCommitAndMergeConflictResolution(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "main.go", Status: "modified", Added: 5, Deleted: 1}},
				Patch: "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n",
			},
		},
	}
	m := NewModel(core)
	tt := ui.NewTester(m.Root, 1280, 900)

	// Revert file via confirmation modal.
	if err := tt.Click(locales.ChangesRevertFile("main.go")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.ChangesRevertConfirm()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Equal(core.reverted, []string{"s-claude:main.go"}) {
		t.Fatalf("reverted = %v", core.reverted)
	}

	// Commit all changes with message.
	m.commitMsg = "feat: polish changes panel"
	tt.Frame()
	if err := tt.Click(locales.ChangesCommit()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Equal(core.commits, []string{"s-claude:feat: polish changes panel"}) || m.commitMsg != "" {
		t.Fatalf("commits = %v, commitMsg = %q", core.commits, m.commitMsg)
	}

	// AI Commit button sends commit prompt to active session.
	if err := tt.Click(locales.ChangesAICommit()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if sent := core.sentMessages(); len(sent) != 1 || sent[0].text != locales.ChangesAICommitPrompt() {
		t.Fatalf("AI commit sent = %+v", sent)
	}

	// Merge conflict opens conflict resolution modal and hands off to parent agent.
	child := agent.Snapshot{
		ID: "kid-1", ParentID: "s-claude", Title: "Fix parser",
		Provider: agent.Codex, Status: agent.StatusDone,
		Worktree: "/wt/kid-1", Branch: "agent-desk/fix-parser-1",
	}
	core.replace(append(core.Sessions(), child))
	core.mu.Lock()
	core.changes["kid-1"] = changes.Result{State: changes.Ready, Changes: gitx.Changes{Files: []gitx.FileChange{{Path: "parser.go", Status: "modified"}}}}
	core.mu.Unlock()
	m.Refresh()
	core.mergeErr = app.ErrMergeConflict
	m.merge(child)
	tt.Frame()
	if m.mergeConflict != "kid-1" {
		t.Fatalf("mergeConflict = %q, want kid-1", m.mergeConflict)
	}
	if err := tt.Click(locales.MergeResolveWithAgent()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	sent := core.sentMessages()
	// The parent's agent gets exactly the child's previewed changes, as a
	// patch file, never the branch, which holds more than the preview.
	if len(sent) != 2 || sent[1].sessionID != "s-claude" || !strings.Contains(sent[1].text, "/fake/kid-1/changes.patch") ||
		!strings.Contains(sent[1].text, "- parser.go") || strings.Contains(sent[1].text, "agent-desk/fix-parser-1") {
		t.Fatalf("conflict resolve sent = %+v", sent)
	}
}
