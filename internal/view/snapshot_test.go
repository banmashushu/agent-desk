//go:build snapshot

package view

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

// TestSnapshotInbox renders the approval inbox open over the window.
func TestSnapshotInbox(t *testing.T) {
	dir := os.Getenv("SNAPSHOT_DIR")
	if dir == "" {
		t.Skip("SNAPSHOT_DIR not set")
	}
	m := NewModel(twoWaitingCore())
	tt := ui.NewTester(m.Root, 1280, 820)
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "inbox-closed.png"), tt)
	if err := tt.Click(locales.TitleBarInbox()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "inbox.png"), tt)
}

// TestSnapshot renders the window to PNG files for a visual check. Run with:
// SNAPSHOT_DIR=/tmp/shots go test -tags snapshot -run TestSnapshot ./internal/view
func TestSnapshot(t *testing.T) {
	dir := os.Getenv("SNAPSHOT_DIR")
	if dir == "" {
		t.Skip("SNAPSHOT_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		// A fresh model per image, so one image's scroll state cannot leak into the next.
		m := NewModel(app.NewDesk(app.NewDemo(time.Now), nil))
		tt := ui.NewTesterWith(m.Root, 1280, 820, ui.TesterOptions{Dark: dark})
		tt.Advance(2 * time.Second)
		name := "light.png"
		if dark {
			name = "dark.png"
		}
		writePNG(t, filepath.Join(dir, name), tt)
	}

	core := newFakeCore()
	core.quotas = []quota.Snapshot{
		codexQuota(card("a", quota.CardAvailable), card("b", quota.CardUnknown)),
		claudeQuota(),
	}
	m := NewModel(core)
	m.now = func() time.Time { return quotaNow }
	tt := ui.NewTester(m.Root, 1280, 820)
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "quota.png"), tt)
	if err := tt.Click(locales.QuotaCardUse()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "confirm.png"), tt)

	// A session waiting on an approval, with notes, and the new-session dialog.
	waiting := waitingCore()
	sessions := waiting.Sessions()
	sessions[1] = sessions[1].
		WithItem(agent.Item{ID: "n1", Kind: agent.ItemNote, Code: agent.NoteDisconnected}).
		WithItem(agent.Item{ID: "n2", Kind: agent.ItemNote, Code: agent.NoteAgentError, Text: "usage limit reached"}).
		WithApproval(agent.Approval{
			ID: "p1", Kind: agent.ApprovalPermissions, Detail: "needs to fetch the module index",
			Access:  []agent.Access{{Kind: agent.AccessNetwork}, {Kind: agent.AccessWrite, Path: "~/go/pkg/mod"}},
			Options: []agent.Decision{agent.Allow, agent.AllowForSession, agent.Deny},
		})
	sessions[1].ModelChoice = "gpt-sol"
	waiting.replace(sessions)
	waiting.models = modelCore().models
	m = NewModel(waiting)
	m.Select("s-codex")
	tt = ui.NewTester(m.Root, 1280, 820)
	tt.Advance(2 * time.Second)
	writePNG(t, filepath.Join(dir, "approval.png"), tt)
	m.home = "/Users/me/projects/shop"
	m.openNewSession()
	tt.Frame()
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "newsession.png"), tt)
}

func writePNG(t *testing.T, path string, tt *ui.Tester) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestSnapshotSettings renders the settings page, light and dark.
func TestSnapshotSettings(t *testing.T) {
	dir := os.Getenv("SNAPSHOT_DIR")
	if dir == "" {
		t.Skip("SNAPSHOT_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		r := newSettingsRig(t)
		archivedWT := wtInfo("/wt/agent-desk-3b4c5d6e", false, "Refactor the parser")
		archivedWT.Archived = true
		r.core.worktrees = []app.WorktreeInfo{wtInfo("/wt/agent-desk-1a2b3c4d", false, "Claude task"), wtInfo("/wt/agent-desk-5e6f7a8b", true, ""), archivedWT, wtInfo("/wt/agent-desk-9c0d1e2f", false, "")}
		r.core.archived = []agent.Snapshot{
			{ID: "a1", Title: "Refactor the parser", Provider: agent.Claude},
			{ID: "a2", ParentID: "a1", Title: "Write parser tests", Provider: agent.Codex},
			{ID: "a3", Title: "Fix login redirect", Provider: agent.Codex},
		}
		tt := ui.NewTester(r.m.Root, 1280, 1700)
		tt.SetDark(dark)
		r.m.OpenSettings()
		tt.Frame()
		tt.Advance(time.Second)
		name := "settings-light.png"
		if dark {
			name = "settings-dark.png"
		}
		writePNG(t, filepath.Join(dir, name), tt)
	}
}

// TestSnapshotModelPicker renders the composer's model picker open over a
// long list, which must scroll inside its popup.
func TestSnapshotModelPicker(t *testing.T) {
	dir := os.Getenv("SNAPSHOT_DIR")
	if dir == "" {
		t.Skip("SNAPSHOT_DIR not set")
	}
	core := newFakeCore()
	var models []agent.Model
	for _, name := range []string{"Opus 5.5", "Fable 5.2", "Sonnet 5.5", "Haiku 5.5", "Fable 5.1", "Haiku 4.5", "Sonnet 5", "Opus 5", "Fable 5", "Opus 4.8", "Sonnet 4.6"} {
		models = append(models, agent.Model{ID: name, Name: name})
	}
	core.models = map[agent.Provider][]agent.Model{agent.Claude: models}
	sessions := core.Sessions()
	sessions[0].ModelChoice = "Opus 5"
	core.replace(sessions)
	m := NewModel(core)
	tt := ui.NewTester(m.Root, 1280, 820)
	if err := tt.Click("Opus 5"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "model-picker.png"), tt)
}

// TestSnapshotPermissionPicker renders the composer's permission picker open.
func TestSnapshotPermissionPicker(t *testing.T) {
	dir := os.Getenv("SNAPSHOT_DIR")
	if dir == "" {
		t.Skip("SNAPSHOT_DIR not set")
	}
	m := NewModel(newFakeCore())
	tt := ui.NewTester(m.Root, 1280, 820)
	if err := tt.Click(locales.PermissionAsk()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "permission-picker.png"), tt)
}

// TestSnapshotOverview renders the agents overview over two trees.
func TestSnapshotOverview(t *testing.T) {
	dir := os.Getenv("SNAPSHOT_DIR")
	if dir == "" {
		t.Skip("SNAPSHOT_DIR not set")
	}
	core := parentCore()
	sessions := core.Sessions()
	for i := range sessions {
		if sessions[i].ID == "kid-1" {
			sessions[i].Branch = "agent-desk/write-parser-tests-1a2b"
			sessions[i].Permission = agent.PermissionEdit
		}
	}
	core.replace(append(sessions, agent.Snapshot{ID: "g", ParentID: "kid-1", Title: "Fuzz the tokenizer", Provider: agent.Codex, Status: agent.StatusDone,
		Items: []agent.Item{{Kind: agent.ItemAgent, Text: "Found and fixed two crashes."}}}))
	m := NewModel(core)
	m.OpenOverview()
	tt := ui.NewTester(m.Root, 1280, 820)
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "overview.png"), tt)
}
