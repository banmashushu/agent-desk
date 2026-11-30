package view

import (
	"strings"
	"testing"

	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestGitTreeModalSwitchCreateMergeAndInspectCommit(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Branch: "main",
				Ahead:  2,
				Behind: 1,
			},
		},
	}
	core.gitTree = gitx.GitTree{
		Root:   "/src/app",
		Branch: "main",
		Ahead:  2,
		Behind: 1,
		Branches: []gitx.BranchInfo{
			{Name: "main", Current: true, Ahead: 2, Behind: 1, Commit: "abc1234", Subject: "latest", RelDate: "2m ago"},
			{Name: "feat/ui", Current: false, Commit: "def5678", Subject: "wip ui", RelDate: "1h ago"},
		},
		Worktrees: []gitx.RepoWorktree{
			{Path: "/src/app", Branch: "main", Current: true},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "abc1234", Refs: []string{"HEAD -> main"}, Subject: "latest", Author: "Dev", RelDate: "2m ago"},
			{Graph: "* ", Hash: "def5678", Refs: []string{"feat/ui"}, Subject: "wip ui", Author: "Dev", RelDate: "1h ago"},
		},
	}
	core.commitInfo = map[string]gitx.CommitDetail{
		"abc1234": {Hash: "abc1234", Subject: "latest", Author: "Dev", Patch: "+func hello() {}\n"},
		"def5678": {Hash: "def5678", Subject: "wip ui", Author: "Dev", Patch: "+// new ui\n"},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)

	// Live branch badge shows even for non-worktree session with ahead/behind.
	if !tt.HasText("main ↑2 ↓1") {
		t.Fatalf("live branch badge missing; texts = %q", tt.Texts())
	}

	// Open Git Tree modal by clicking the branch pill.
	if err := tt.Click(locales.GitTreeOpen()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !m.gitTree.open || !tt.HasText("feat/ui") || !tt.HasText("+func hello() {}") {
		t.Fatalf("git tree modal did not populate: open=%v texts=%q", m.gitTree.open, tt.Texts())
	}

	// Click second commit in graph -> loads its patch.
	if err := tt.Click("def5678 wip ui"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("+// new ui") {
		t.Fatalf("selected commit patch missing: %q", tt.Texts())
	}

	// Switch branch to feat/ui.
	if err := tt.Click(locales.GitTreeSwitch() + " feat/ui"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.switched) != 1 || core.switched[0] != "s-claude:feat/ui" {
		t.Fatalf("switched = %v", core.switched)
	}

	// Create a new branch.
	m.gitTree.newBranch = "fix/login"
	tt.Frame()
	if err := tt.Click(locales.GitTreeCreateBranch()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.createdBr) != 1 || core.createdBr[0] != "s-claude:fix/login" {
		t.Fatalf("createdBr = %v", core.createdBr)
	}

	// Click "Ask agent" on selected commit -> populates composer and closes modal.
	if err := tt.Click(locales.GitTreeAskAgent()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.gitTree.open || !strings.Contains(*m.draft("s-claude"), "abc1234") {
		t.Fatalf("ask agent failed: open=%v draft=%q", m.gitTree.open, *m.draft("s-claude"))
	}
}
