package view

import (
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestPhase11CheckpointRevertInlineDiffCommentsAndOpenInIDE(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/src/app"
	sessions[0].Items = []agent.Item{
		{
			ID:         "u-cp1",
			Kind:       agent.ItemUser,
			Text:       "refactor cache layer",
			Checkpoint: "refs/agent-desk/checkpoints/s-claude/u-cp1",
		},
		{ID: "a-1", Kind: agent.ItemAgent, Text: "Done."},
	}
	core.replace(sessions)
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{
					{Path: "cache.go", Status: "modified", Added: 2, Deleted: 1},
					{Path: "store.go", Status: "added", Added: 1},
				},
				Patch: "diff --git a/cache.go b/cache.go\n--- a/cache.go\n+++ b/cache.go\n@@ -10,2 +10,3 @@ func get() {\n-oldLine()\n+newLine()\n+extraLine()\n context()\ndiff --git a/store.go b/store.go\n--- /dev/null\n+++ b/store.go\n@@ -0,0 +1,1 @@\n+package store\n",
			},
		},
	}

	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.Get()
	st.Editor = "cursor"
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}

	m := NewModel(core)
	m.UseSettings(Settings{Store: store})
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }

	var opened []string
	m.openEditor = func(editorID, target string) error {
		opened = append(opened, editorID+":"+target)
		return nil
	}

	tt := newTester(t, m)

	// 1. Checkpoint revert button opens confirmation modal and restores checkpoint.
	if err := tt.Click(locales.CheckpointRevert() + " u-cp1"); err != nil {
		t.Fatalf("click checkpoint revert: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.CheckpointRevertConfirm()); err != nil {
		t.Fatalf("confirm checkpoint revert: %v", err)
	}
	tt.Frame()
	if len(core.checkpoints) != 1 || core.checkpoints[0] != "s-claude:refs/agent-desk/checkpoints/s-claude/u-cp1" {
		t.Fatalf("checkpoints = %v", core.checkpoints)
	}

	// 2. Open in IDE from session More menu and Changes panel file row.
	clickSessionMenu(t, tt, locales.OpenInEditor("Cursor"))
	tt.Frame()
	if err := tt.Click(locales.OpenInEditor("Cursor") + " cache.go"); err != nil {
		t.Fatalf("click open file in IDE: %v", err)
	}
	tt.Frame()
	if len(opened) != 2 || filepath.ToSlash(opened[0]) != "cursor:/src/app" || filepath.ToSlash(opened[1]) != "cursor:/src/app/cache.go" {
		t.Fatalf("opened in IDE = %v", opened)
	}

	// 3. Inline Diff review comments: open modal, comment on line 10, send to agent.
	if err := tt.Click(locales.ChangesExpand()); err != nil {
		t.Fatalf("open diff modal: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.DiffAddComment("10")); err != nil {
		t.Fatalf("click line 10 gutter: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	m.diffCommentDraft = "Please handle nil error here"
	tt.Frame()
	if err := tt.Click(locales.DiffCommentSave()); err != nil {
		t.Fatalf("save diff comment: %v", err)
	}
	tt.Frame()
	if len(m.diffComments["s-claude"]) != 1 || m.diffComments["s-claude"][0].Line != 10 {
		t.Fatalf("diffComments = %+v", m.diffComments["s-claude"])
	}
	if err := tt.Click(locales.DiffSendComments("1")); err != nil {
		t.Fatalf("send diff comments: %v", err)
	}
	tt.Frame()
	sent := core.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].text, "cache.go:10") || !strings.Contains(sent[0].text, "Please handle nil error here") {
		t.Fatalf("sent review prompt = %+v", sent)
	}
	if m.diffOpen || len(m.diffComments["s-claude"]) != 0 {
		t.Fatalf("diff modal should close and clear comments: open=%v comments=%+v", m.diffOpen, m.diffComments["s-claude"])
	}
}
