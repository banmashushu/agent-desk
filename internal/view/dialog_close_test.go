package view

import (
	"testing"
	"time"

	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

// TestEveryDialogAnimatesAway keeps each dialog on screen while it plays
// its way out after it is closed, with what it showed, and gone after.
func TestEveryDialogAnimatesAway(t *testing.T) {
	cases := []struct {
		name  string
		open  func(m *Model, core *fakeCore)
		shows func() string
	}{
		{"revert", func(m *Model, _ *fakeCore) { m.requestRevert("s-claude", "a.go") }, func() string { return locales.ChangesRevertBody("a.go") }},
		{"checkpoint", func(m *Model, _ *fakeCore) {
			m.checkpointTarget = checkpointReq{sessionID: "s-claude", ref: "refs/x", prompt: "the prompt"}
		}, func() string { return locales.CheckpointRevertBody("the prompt") }},
		{"merge", func(m *Model, _ *fakeCore) { m.confirmMerge = "s-codex" }, func() string { return locales.MergeTitle("Codex task") }},
		{"reset card", func(m *Model, core *fakeCore) {
			core.quotas = []quota.Snapshot{codexQuota(card("c1", quota.CardAvailable))}
			m.Refresh()
			m.askToRedeem(card("c1", quota.CardAvailable))
		}, func() string { return "Full reset c1" }},
		{"env", func(m *Model, _ *fakeCore) { m.envDlg.open = true }, func() string { return locales.EnvAddTitle() }},
		{"new session", func(m *Model, _ *fakeCore) { m.openNewSession() }, func() string { return locales.NewSessionTitle() }},
		{"palette", func(m *Model, _ *fakeCore) { m.palette.open = true }, func() string { return locales.PaletteTitle() }},
		{"pull request", func(m *Model, _ *fakeCore) { m.prDlg.open = true }, func() string { return locales.PrCreateTitle() }},
		{"shortcuts", func(m *Model, _ *fakeCore) { m.shortcutsOpen = true }, func() string { return locales.ShortcutsTitle() }},
		{"handoff", func(m *Model, _ *fakeCore) {
			m.handoff.open, m.handoff.sourceID = true, "s-claude"
		}, func() string { return locales.HandoffTitle() }},
		{"github", func(m *Model, _ *fakeCore) { m.OpenGitHub() }, func() string { return locales.GhTitle() }},
		{"arena", func(m *Model, _ *fakeCore) { m.OpenArena() }, func() string { return locales.ArenaTitle() }},
		{"diff", func(m *Model, core *fakeCore) {
			core.changes = map[string]changes.Result{"s-claude": {State: changes.Ready, Changes: gitx.Changes{
				Files: []gitx.FileChange{{Path: "a.go", Status: "modified", Added: 1}},
				Patch: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,0 +1,1 @@\n+closing line\n",
			}}}
			m.openDiffModal(core.changes["s-claude"].Changes.Files)
		}, func() string { return "closing line" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core := newFakeCore()
			m := NewModel(core)
			m.now = func() time.Time { return quotaNow }
			tt := newTester(t, m)
			base := countText(tt, tc.shows())
			tc.open(m, core)
			tt.Frame()
			tt.Advance(time.Second)
			if countText(tt, tc.shows()) != base+1 {
				t.Fatalf("the dialog did not open: %q", tt.Texts())
			}
			clickLastNamed(t, tt, "Close")
			tt.Advance(30 * time.Millisecond)
			if countText(tt, tc.shows()) != base+1 {
				t.Fatalf("the dialog left without its animation: %q", tt.Texts())
			}
			tt.Advance(time.Second)
			if countText(tt, tc.shows()) != base {
				t.Fatal("the dialog stayed after closing")
			}
		})
	}
}
