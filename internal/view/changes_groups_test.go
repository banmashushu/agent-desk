package view

import (
	"errors"
	"strings"
	"testing"

	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// stagingCore is the fake core that can stage, and keeps what it was asked.
type stagingCore struct {
	*fakeCore
	calls []string
	err   error
}

func (s *stagingCore) StageFiles(id string, paths []string) error {
	s.calls = append(s.calls, "stage "+id+" "+strings.Join(paths, ","))
	return s.err
}

func (s *stagingCore) UnstageFiles(id string, paths []string) error {
	s.calls = append(s.calls, "unstage "+id+" "+strings.Join(paths, ","))
	return s.err
}

func splitChanges() changes.Result {
	return changes.Result{State: changes.Ready, Changes: gitx.Changes{
		Files: []gitx.FileChange{
			{Path: "a.go", Status: "modified", Added: 2},
			{Path: "new.go", Status: "added", Added: 1, Untracked: true},
			{Path: "done.go", Status: "modified", Added: 1},
		},
		Split:         true,
		Staged:        []gitx.FileChange{{Path: "a.go", Status: "modified", Added: 1}},
		Unstaged:      []gitx.FileChange{{Path: "a.go", Status: "modified", Added: 1}, {Path: "new.go", Status: "added", Added: 1, Untracked: true}},
		StagedPatch:   "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +1,1 @@\n+staged line\n",
		UnstagedPatch: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +2,1 @@\n+unstaged line\n",
	}}
}

func TestThePanelGroupsChangesAsIntelliJDoes(t *testing.T) {
	core := &stagingCore{fakeCore: newFakeCore()}
	core.changes = map[string]changes.Result{"s-claude": splitChanges()}
	m := NewModel(core)
	tt := newTester(t, m)
	for _, want := range []string{
		locales.ChangesFoldGroup(locales.ChangesGroupStaged()), locales.ChangesFoldGroup(locales.ChangesGroupChanges()),
		locales.ChangesFoldGroup(locales.ChangesGroupUntracked()), locales.ChangesFoldGroup(locales.ChangesGroupCommitted()),
		locales.ChangesUnstageFile("a.go"), locales.ChangesStageFile("a.go"), locales.ChangesStageFile("new.go"),
		locales.ChangesUnstageGroup(locales.ChangesGroupStaged()), locales.ChangesStageGroup(locales.ChangesGroupUntracked()),
		locales.ChangesCommitStagedOnly("1"), "new.go", "done.go",
	} {
		if !shows(tt, want) {
			t.Fatalf("the panel lacks %q: %q", want, tt.Texts())
		}
	}
	if shows(tt, locales.ChangesStageFile("done.go")) || shows(tt, locales.ChangesRevertFile("done.go")) {
		t.Fatal("a committed file can be staged or reverted")
	}
	if err := tt.Click(locales.ChangesStageFile("new.go")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.ChangesUnstageGroup(locales.ChangesGroupStaged())); err != nil {
		t.Fatal(err)
	}
	if want := "stage s-claude new.go|unstage s-claude a.go"; strings.Join(core.calls, "|") != want {
		t.Fatalf("calls = %q", core.calls)
	}
	// Each group shows its own patch of a file in both.
	clickLastNamed(t, tt, "a.go")
	tt.Frame()
	if !shows(tt, "+unstaged line") || shows(tt, "+staged line") {
		t.Fatalf("the unstaged row shows the wrong patch: %q", tt.Texts())
	}
	// A group folds away.
	if err := tt.Click(locales.ChangesFoldGroup(locales.ChangesGroupUntracked())); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if shows(tt, "new.go") {
		t.Fatal("a folded group still shows its files")
	}
}

func TestThePanelGroupsByFolder(t *testing.T) {
	core := &stagingCore{fakeCore: newFakeCore()}
	res := splitChanges()
	res.Changes.Unstaged = append(res.Changes.Unstaged, gitx.FileChange{Path: "internal/view/x.go", Status: "modified", Added: 1})
	core.changes = map[string]changes.Result{"s-claude": res}
	m := NewModel(core)
	tt := newTester(t, m)
	if shows(tt, locales.DiffFolderToggle("internal/view")) || !shows(tt, "internal/view") {
		t.Fatalf("the flat list = %q", tt.Texts())
	}
	if err := tt.Click(locales.ChangesByFolder()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !shows(tt, locales.DiffFolderToggle("internal/view")) || !shows(tt, "x.go") {
		t.Fatalf("by folder = %q", tt.Texts())
	}
	if err := tt.Click(locales.DiffFolderToggle("internal/view")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if shows(tt, "x.go") || !shows(tt, locales.ChangesFlatList()) {
		t.Fatalf("a folded folder = %q", tt.Texts())
	}
}

func TestAFailedStageSaysSo(t *testing.T) {
	core := &stagingCore{fakeCore: newFakeCore(), err: errors.New("index.lock exists")}
	core.changes = map[string]changes.Result{"s-claude": splitChanges()}
	m := NewModel(core)
	m.changeIndex("s-claude", []string{"a.go"}, indexStage)
	if len(m.toasts) != 1 || m.toasts[0].Title != locales.ChangesStageFailed() || m.toasts[0].Description != "" {
		t.Fatalf("toasts = %+v", m.toasts)
	}
}

func TestACoreThatCannotStageShowsNoButtons(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{"s-claude": splitChanges()}
	tt := newTester(t, NewModel(core))
	if !shows(tt, locales.ChangesFoldGroup(locales.ChangesGroupStaged())) || shows(tt, locales.ChangesStageFile("new.go")) || shows(tt, locales.ChangesStageGroup(locales.ChangesGroupChanges())) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}
