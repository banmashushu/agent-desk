package view

import (
	"testing"
	"time"

	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestGitTreePushPreviewInspectAndConfirm(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Branch: "main",
				Ahead:  2,
			},
		},
	}
	core.gitTree = gitx.GitTree{
		Root:   "/src/app",
		Branch: "main",
		Ahead:  2,
		Branches: []gitx.BranchInfo{
			{Name: "main", Current: true, Ahead: 2, Commit: "bbb2222", Subject: "second commit", RelDate: "1m ago"},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "bbb2222", Refs: []string{"HEAD -> main"}, Subject: "second commit", RelDate: "1m ago"},
			{Graph: "* ", Hash: "aaa1111", Subject: "first commit", RelDate: "5m ago"},
		},
	}
	core.pushPreview = gitx.PushPreview{
		Branch: "main",
		Target: "origin/main",
		Commits: []gitx.PushCommit{
			{Hash: "bbb2222", Subject: "second commit", RelDate: "1m ago"},
			{Hash: "aaa1111", Subject: "first commit", RelDate: "5m ago"},
		},
		Files: []gitx.FileChange{
			{Path: "internal/view/new_panel.go", Status: "added", Added: 42},
			{Path: "internal/app/desk.go", Status: "modified", Added: 10, Deleted: 3},
			{Path: "old.go", Status: "deleted", Deleted: 18},
		},
	}
	core.commitInfo = map[string]gitx.CommitDetail{
		"bbb2222": {
			Hash: "bbb2222", Subject: "second commit",
			Patch: "diff --git a/internal/view/new_panel.go b/internal/view/new_panel.go\n--- /dev/null\n+++ b/internal/view/new_panel.go\n@@ -0,0 +1,1 @@\n+// panel\n",
		},
		"aaa1111": {
			Hash: "aaa1111", Subject: "first commit",
			Patch: "diff --git a/internal/app/desk.go b/internal/app/desk.go\n--- a/internal/app/desk.go\n+++ b/internal/app/desk.go\n@@ -1,1 +1,1 @@\n-old()\n+new()\n",
		},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)

	if err := tt.Click(locales.GitTreeOpen()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Clicking Push opens the preview card instead of pushing immediately.
	if err := tt.Click(locales.GitTreePush()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !m.gitTree.pushPreview.open {
		t.Fatal("push preview should be open after clicking Push")
	}
	for _, op := range core.gitOps {
		if op == "push:s-claude" {
			t.Fatalf("PushGit should not run before clicking Confirm Push; gitOps=%v", core.gitOps)
		}
	}
	for _, want := range []string{
		locales.GitTreePushPreviewTitle("main", "origin/main"),
		locales.GitTreePushPreviewSummary("2", "3"),
		"new_panel.go",
		"desk.go",
		"old.go",
		"+42",
		"-18",
		locales.GitTreePushConfirm(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("push preview missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Clicking an outgoing commit in the preview selects it in the diff inspector below.
	if err := tt.Click("aaa1111 first commit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.gitTree.selectedCommit != "aaa1111" {
		t.Fatalf("selectedCommit = %q, want aaa1111", m.gitTree.selectedCommit)
	}

	// Clicking Confirm Push closes the preview and executes PushGit.
	if err := tt.Click(locales.GitTreePushConfirm()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.gitTree.pushPreview.open {
		t.Fatal("push preview should close after confirming push")
	}
	foundPush := false
	for _, op := range core.gitOps {
		if op == "push:s-claude" {
			foundPush = true
		}
	}
	if !foundPush {
		t.Fatalf("expected push:s-claude in gitOps, got %v", core.gitOps)
	}
}

func TestGitTreeAutoFetchUpdatesRemoteBadgesAndTimestamp(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State:   changes.Ready,
			Changes: gitx.Changes{Branch: "main"},
		},
	}
	core.gitTree = gitx.GitTree{
		Root:   "/src/app",
		Branch: "main",
		Branches: []gitx.BranchInfo{
			{Name: "main", Current: true, Commit: "aaa1111", Subject: "local"},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "aaa1111", Refs: []string{"HEAD -> main"}, Subject: "local"},
		},
	}

	fixedNow := time.Date(2026, 12, 3, 17, 25, 0, 0, time.Local)
	m := NewModel(core)
	m.now = func() time.Time { return fixedNow }
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)

	if err := tt.Click(locales.GitTreeOpen()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Simulate remote getting 3 new commits before auto-fetch completes.
	core.gitTree.Behind = 3
	core.gitTree.Branches[0].Behind = 3

	m.autoFetchOnce("s-claude")
	tt.Frame()

	if len(core.gitOps) != 1 || core.gitOps[0] != "fetch:s-claude" {
		t.Fatalf("expected autoFetchOnce to run FetchGit, got gitOps=%v", core.gitOps)
	}
	if m.gitTree.lastFetchedAt.IsZero() {
		t.Fatal("expected lastFetchedAt to be recorded")
	}
	if !tt.HasText(locales.GitTreeAutoFetchedAt("17:25")) {
		t.Fatalf("expected synced timestamp text %q, texts=%q", locales.GitTreeAutoFetchedAt("17:25"), tt.Texts())
	}
	if !tt.HasText("↓3") {
		t.Fatalf("expected updated ↓3 behind badge after auto-fetch, texts=%q", tt.Texts())
	}
}

func TestGitTreeTagsRemoteVisibilityAndPushTag(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State:   changes.Ready,
			Changes: gitx.Changes{Branch: "main", Ahead: 1},
		},
	}
	core.gitTree = gitx.GitTree{
		Root:   "/src/app",
		Branch: "main",
		Ahead:  1,
		Branches: []gitx.BranchInfo{
			{Name: "main", Current: true, Ahead: 1, Commit: "bbb2222", Subject: "release prep"},
		},
		Tags: []gitx.TagInfo{
			{Name: "v0.6.0", Hash: "bbb2222", Subject: "v0.6.0", Annotated: true},
			{Name: "v0.5.1", Hash: "aaa1111", Subject: "v0.5.1", Annotated: true},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "bbb2222", Refs: []string{"HEAD -> main", "tag: v0.6.0"}, Subject: "release prep"},
			{Graph: "* ", Hash: "aaa1111", Refs: []string{"tag: v0.5.1"}, Subject: "previous"},
		},
	}
	core.remoteName = "origin"
	core.remoteTags = map[string]string{
		"v0.5.1": "aaa1111",
		"v0.5.0": "9990000", // remote-only tag
	}
	core.pushPreview = gitx.PushPreview{
		Branch:  "main",
		Target:  "origin/main",
		Commits: []gitx.PushCommit{{Hash: "bbb2222", Subject: "release prep"}},
		Files:   []gitx.FileChange{{Path: "main.go", Status: "modified", Added: 5}},
	}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)

	if err := tt.Click(locales.GitTreeOpen()); err != nil {
		t.Fatal(err)
	}
	m.loadRemoteTags("s-claude")
	tt.Frame()

	// All 3 tag states should be visible: local-only v0.6.0, synced v0.5.1, remote-only v0.5.0.
	for _, want := range []string{
		locales.GitTreeTags(),
		"v0.6.0",
		locales.GitTreeTagLocal(),
		"v0.5.1",
		locales.GitTreeTagSynced(),
		"v0.5.0",
		locales.GitTreeTagRemoteOnly(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("tags panel missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Clicking inline Push Tag button on v0.6.0 runs PushTag.
	if err := tt.Click(locales.GitTreeTagPush() + " v0.6.0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.gitOps) != 1 || core.gitOps[0] != "tag-push:s-claude:v0.6.0" {
		t.Fatalf("expected tag-push:s-claude:v0.6.0, got %v", core.gitOps)
	}

	// Open Push Preview -> toggle "Push tags too" -> confirm pushes both branch and tags.
	if err := tt.Click(locales.GitTreePush()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.GitTreePushPreviewTags() + ":") {
		t.Fatalf("expected unpushed tags strip in Push Preview; texts=%q", tt.Texts())
	}
	if err := tt.Click(locales.GitTreePushIncludeTags("1")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.GitTreePushConfirmWithTags()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.gitOps) < 3 || core.gitOps[1] != "push:s-claude" || core.gitOps[2] != "tag-push-tags:s-claude:v0.6.0" {
		t.Fatalf("expected push + the listed unpushed tag, got %v", core.gitOps)
	}
}

func TestGitTreeCreateTagOnCommitAndDeleteLocalAndRemote(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State:   changes.Ready,
			Changes: gitx.Changes{Branch: "main"},
		},
	}
	core.gitTree = gitx.GitTree{
		Root:   "/src/app",
		Branch: "main",
		Branches: []gitx.BranchInfo{
			{Name: "main", Current: true, Commit: "bbb2222", Subject: "release prep"},
		},
		Tags: []gitx.TagInfo{
			{Name: "v0.5.1", Hash: "bbb2222", Subject: "v0.5.1"},
			{Name: "v0.4.0", Hash: "aaa1111", Subject: "older release"},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "bbb2222", Refs: []string{"HEAD -> main", "tag: v0.5.1"}, Subject: "release prep"},
		},
	}
	core.remoteName = "origin"
	core.remoteTags = map[string]string{"v0.5.1": "bbb2222", "v0.4.0": "aaa1111"}

	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	tt := newTester(t, m)

	if err := tt.Click(locales.GitTreeOpen()); err != nil {
		t.Fatal(err)
	}
	m.loadRemoteTags("s-claude")
	// Filter tags by name via dedicated tagQuery search box.
	m.gitTree.tagQuery = "0.4"
	tt.Frame()
	if !tt.HasText("v0.4.0") || !tt.HasText("1/2") {
		t.Fatalf("expected filtered tag v0.4.0 with 1/2 count; texts=%q", tt.Texts())
	}
	m.gitTree.tagQuery = "nonexistent-tag"
	tt.Frame()
	if !tt.HasText(locales.GitTreeTagNoMatch()) {
		t.Fatalf("expected %q when no tag matches; texts=%q", locales.GitTreeTagNoMatch(), tt.Texts())
	}
	m.gitTree.tagQuery = ""

	// Simulate choosing "Create tag here…" from commit bbb2222 context menu.
	m.openCreateTag("bbb2222", "release prep")
	tt.Frame()

	if !tt.HasText(locales.GitTreeTagPushAfterCreate()) || !tt.HasText("bbb2222") {
		t.Fatalf("create tag banner missing; texts=%q", tt.Texts())
	}
	// Fill tag name + annotation message and toggle push immediately.
	m.gitTree.newTagName = "v0.5.2"
	m.gitTree.newTagMsg = "Release v0.5.2"
	if err := tt.Click(locales.GitTreeTagPushAfterCreate()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.GitTreeTagCreate()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.gitOps) < 2 || core.gitOps[0] != "tag-create:s-claude:v0.5.2:bbb2222:Release v0.5.2" || core.gitOps[1] != "tag-push:s-claude:v0.5.2" {
		t.Fatalf("expected tag-create + tag-push, got %v", core.gitOps)
	}

	// Open dedicated remote tag deletion confirmation modal -> Cancel should NOT delete.
	m.confirmDeleteRemoteTag("s-claude", "v0.5.1", true)
	tt.Frame()
	if !tt.HasText(locales.GitTreeTagDeleteModalTitle()) || !tt.HasText(locales.GitTreeTagConfirmDeleteBoth("v0.5.1")) {
		t.Fatalf("delete remote tag confirmation modal missing; texts=%q", tt.Texts())
	}
	if err := tt.Click(locales.QuitCancel()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.gitOps) != 2 {
		t.Fatalf("cancel should not execute deletion; gitOps=%v", core.gitOps)
	}

	// Re-open and Confirm -> deletes remote + local tag.
	m.confirmDeleteRemoteTag("s-claude", "v0.5.1", true)
	tt.Frame()
	if err := tt.Click(locales.GitTreeTagDeleteConfirmOk()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(core.gitOps) < 4 || core.gitOps[2] != "tag-delete-remote:s-claude:v0.5.1" || core.gitOps[3] != "tag-delete:s-claude:v0.5.1" {
		t.Fatalf("expected remote+local tag deletion, got %v", core.gitOps)
	}
}
