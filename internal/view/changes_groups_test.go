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

func TestThePanelGroupsStagedAndUnstagedChanges(t *testing.T) {
	core := &stagingCore{fakeCore: newFakeCore()}
	core.changes = map[string]changes.Result{"s-claude": splitChanges()}
	m := NewModel(core)
	tt := newTester(t, m)
	for _, want := range []string{locales.ChangesStaged("1"), locales.ChangesUnstaged("2"), locales.ChangesCommittedSinceBase("1"),
		locales.ChangesUnstageFile("a.go"), locales.ChangesStageFile("a.go"), locales.ChangesStageFile("new.go"),
		locales.ChangesStageAll(), locales.ChangesUnstageAll(), locales.ChangesCommitStagedOnly("1"), "U"} {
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
	if err := tt.Click(locales.ChangesUnstageAll()); err != nil {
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
	if !shows(tt, locales.ChangesStaged("1")) || shows(tt, locales.ChangesStageAll()) || shows(tt, locales.ChangesStageFile("new.go")) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}
