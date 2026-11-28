package view

import (
	"testing"

	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

const samplePatch = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,2 @@\n one\n-two\n+TWO\n"

func TestThePanelListsTheSessionsChanges(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Branch, sessions[0].Worktree = "agent-desk/tests-1", "/wt/x"
	core.replace(sessions)
	core.changes = map[string]changes.Result{"s-claude": {State: changes.Ready, Changes: gitx.Changes{
		Files: []gitx.FileChange{{Path: "a.go", Status: "modified", Added: 1, Deleted: 1}, {Path: "new.txt", Status: "added", Added: 3}},
		Patch: samplePatch,
	}}}
	m := NewModel(core)
	tt := newTester(t, m)
	for _, want := range []string{"a.go", "new.txt", "+1", "−1", locales.ChangesBranch("agent-desk/tests-1")} {
		if !tt.HasText(want) {
			t.Errorf("panel lacks %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("+TWO") {
		t.Fatal("a file's patch shows only when opened")
	}
	if err := tt.Click("a.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("+TWO") || !tt.HasText("-two") {
		t.Fatalf("the opened file shows its patch: %q", tt.Texts())
	}
	if err := tt.Click(locales.ChangesRefresh()); err != nil {
		t.Fatal(err)
	}
	if len(core.refreshedChanges) != 1 || core.refreshedChanges[0] != "s-claude" {
		t.Fatalf("refreshed = %v", core.refreshedChanges)
	}
}

func TestThePanelSaysWhyThereIsNothing(t *testing.T) {
	cases := map[changes.State]string{
		changes.Loading: locales.ChangesLoading(),
		changes.NotRepo: locales.ChangesNotRepo(),
		changes.Failed:  locales.ChangesFailed(),
		changes.Ready:   locales.PanelChangesEmpty(),
	}
	for st, want := range cases {
		core := newFakeCore()
		core.changes = map[string]changes.Result{"s-claude": {State: st}}
		tt := newTester(t, NewModel(core))
		if !tt.HasText(want) {
			t.Errorf("state %v lacks %q", st, want)
		}
	}
}

func TestPatchLinesAreCapped(t *testing.T) {
	long := "diff --git a/b b/b\n--- a/b\n+++ b/b\n@@ -0,0 +1,500 @@\n"
	for i := 0; i < 500; i++ {
		long += "+line\n"
	}
	lines, more := patchLines(long, "b")
	if len(lines) != maxPatchLines || more == 0 {
		t.Fatalf("lines %d, more %d", len(lines), more)
	}
	if lines, _ := patchLines(samplePatch, "missing.go"); len(lines) != 0 {
		t.Fatal("a file the patch lacks has no lines")
	}
}
