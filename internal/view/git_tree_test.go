package view

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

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
		Stashes: []gitx.StashEntry{
			{Ref: "stash@{0}", SHA: "0123456789abcdef0123456789abcdef01234567", Message: "WIP on main: quick save", RelDate: "5m ago"},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "abc1234", Refs: []string{"HEAD -> main"}, Subject: "latest", Author: "Dev", RelDate: "2m ago"},
			{Graph: "* ", Hash: "def5678", Refs: []string{"feat/ui"}, Subject: "wip ui", Author: "Dev", RelDate: "1h ago"},
		},
	}
	core.commitInfo = map[string]gitx.CommitDetail{
		"abc1234": {
			Hash: "abc1234", Subject: "latest", Author: "Dev",
			Patch: "diff --git a/hello.go b/hello.go\n--- a/hello.go\n+++ b/hello.go\n@@ -1,1 +1,1 @@\n-func oldHello() {}\n+func hello() {}\n",
		},
		"def5678": {
			Hash: "def5678", Subject: "wip ui", Author: "Dev",
			Patch: "diff --git a/ui.go b/ui.go\n--- /dev/null\n+++ b/ui.go\n@@ -0,0 +1,1 @@\n+// new ui\n",
		},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)

	// Live branch badge shows even for non-worktree session with ahead/behind.
	if !tt.HasText("main ↑2 ↓1") {
		t.Fatalf("live branch badge missing; texts = %q", tt.Texts())
	}

	// Open Git Tree modal by clicking the branch pill -> IDEA side-by-side Before/After diff renders!
	if err := tt.Click(locales.GitTreeOpen()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !m.gitTree.open || !tt.HasText("feat/ui") || !tt.HasText(locales.DiffBefore()) || !tt.HasText(locales.DiffAfter()) || !tt.HasText("hello.go") {
		t.Fatalf("git tree modal side-by-side diff missing: open=%v texts=%q", m.gitTree.open, tt.Texts())
	}

	// Fetch, Pull, Push toolbar and Stashes panel actions work.
	if !tt.HasText("WIP on main: quick save") {
		t.Fatalf("stash row missing: %q", tt.Texts())
	}
	if err := tt.Click(locales.GitTreeFetch()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.GitTreeStashPop() + " stash@{0}"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.gitOps) < 2 || core.gitOps[0] != "fetch:s-claude" || core.gitOps[1] != "stash-pop:s-claude:0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("gitOps = %v", core.gitOps)
	}

	// Click second commit in graph -> loads its side-by-side patch.
	if err := tt.Click("def5678 wip ui"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("ui.go") || !tt.HasText("// new ui") {
		t.Fatalf("selected commit patch missing: %q", tt.Texts())
	}

	// Dirty checkout triggers Smart Checkout banner; clicking Smart Checkout invokes SmartSwitchBranch(restoreStash=true).
	core.switchErr = gitx.ErrDirtyCheckout
	core.smartRes = gitx.SmartSwitchResult{Stashed: true, PopConflict: true}
	if err := tt.Click(locales.GitTreeSwitch() + " feat/ui"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.gitTree.dirtyBranch != "feat/ui" || !tt.HasText(locales.GitTreeSmartSwitch()) {
		t.Fatalf("smart checkout banner missing: dirty=%q texts=%q", m.gitTree.dirtyBranch, tt.Texts())
	}
	if err := tt.Click(locales.GitTreeSmartSwitch()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.smartSw) != 1 || core.smartSw[0] != "s-claude:feat/ui:smart" {
		t.Fatalf("smartSw = %v", core.smartSw)
	}
	// PopConflict shows conflict banner; clicking Ask Agent to resolve sends prompt & closes modal.
	if m.gitTree.conflictKind != "pop" || !tt.HasText(locales.GitTreeResolveWithAgent()) {
		t.Fatalf("pop conflict banner missing: kind=%q texts=%q", m.gitTree.conflictKind, tt.Texts())
	}
	if err := tt.Click(locales.GitTreeResolveWithAgent()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.gitTree.open {
		t.Fatal("modal should close after sending conflict resolution to agent")
	}
	sent := core.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].text, "feat/ui") {
		t.Fatalf("conflict prompt sent = %+v", sent)
	}
}

func TestGitTreeModalScalesWithWindowSize(t *testing.T) {
	core := newFakeCore()
	core.gitTree = gitx.GitTree{
		Root:   "/src/app",
		Branch: "main",
		Branches: []gitx.BranchInfo{
			{Name: "main", Current: true, Commit: "abc1234", Subject: "latest"},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "abc1234", Refs: []string{"HEAD -> main"}, Subject: "latest"},
		},
	}

	makeModal := func(w, h int) float32 {
		m := NewModel(core)
		m.background = func(f func()) { f() }
		m.post = func(f func()) { f() }
		m.OpenGitTree()
		tt := ui.NewTester(m.Root, w, h)
		box, ok := tt.Find(locales.GitTreeFetch())
		if !ok {
			t.Fatalf("width %d: fetch button not found", w)
		}
		return box.X
	}

	smallX := makeModal(1100, 760)
	largeX := makeModal(1920, 1200)
	if largeX <= smallX+400 {
		t.Fatalf("expected Git Tree modal to expand with larger window: smallX=%v largeX=%v", smallX, largeX)
	}
}

func TestGitTreeManyChangedFilesKeepDiffVisible(t *testing.T) {
	var patch strings.Builder
	for i := 1; i <= 40; i++ {
		name := fmt.Sprintf("internal/pkg/file_%02d.go", i)
		fmt.Fprintf(&patch, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n@@ -1,1 +1,1 @@\n-old_%02d\n+new_%02d\n", name, name, name, name, i, i)
	}
	core := newFakeCore()
	core.gitTree = gitx.GitTree{
		Root:   "/src/app",
		Branch: "main",
		Branches: []gitx.BranchInfo{
			{Name: "main", Current: true, Commit: "big1234", Subject: "big commit"},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "big1234", Refs: []string{"HEAD -> main"}, Subject: "big commit"},
		},
	}
	core.commitInfo = map[string]gitx.CommitDetail{
		"big1234": {
			Hash: "big1234", Subject: "big commit", Author: "Dev", Date: "2026-12-01",
			Patch: patch.String(),
		},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.OpenGitTree()
	tt := newTester(t, m)

	// Even with 40 files, the Diff Before/After header and diff lines stay cleanly visible!
	if !tt.HasText(locales.DiffBefore()) || !tt.HasText(locales.DiffAfter()) || !tt.HasText("new_01") {
		t.Fatalf("diff viewer crushed by 40-file list; texts = %q", tt.Texts())
	}
	// Filter narrows file list and clicking a file switches the diff.
	m.gitTree.fileQuery = "file_25"
	tt.Frame()
	if err := tt.Click("internal/pkg/file_25.go"); err != nil {
		t.Fatalf("click filtered commit file: %v", err)
	}
	tt.Frame()
	if !tt.HasText("new_25") {
		t.Fatalf("expected filtered file diff new_25; texts = %q", tt.Texts())
	}
}
