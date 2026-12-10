package view

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

func clickSessionMenu(t *testing.T, tt *ui.Tester, item string) {
	t.Helper()
	if err := tt.Click(locales.SessionMoreActions()); err != nil {
		t.Fatalf("open session menu: %v", err)
	}
	tt.Frame()
	if err := tt.Click(item); err != nil {
		t.Fatalf("click session menu item %q: %v (texts=%q)", item, err, tt.Texts())
	}
}

func TestTheHeaderArchivesAUserSession(t *testing.T) {
	core := newFakeCore()
	core.replace(append(core.Sessions(), agent.Snapshot{ID: "kid", ParentID: "s-claude", Title: "Kid", Status: agent.StatusDone}))
	m := NewModel(core)
	tt := newTester(t, m)
	clickSessionMenu(t, tt, locales.ArchiveSession())
	tt.Frame()
	if inSnapshotList(core.Sessions(), "s-claude") || inSnapshotList(core.Sessions(), "kid") || len(core.ArchivedSessions()) != 2 {
		t.Fatalf("sessions %+v archived %+v", core.Sessions(), core.ArchivedSessions())
	}
	if !tt.HasText(locales.Archived("Claude task")) || m.selected == "s-claude" {
		t.Fatalf("selected %q, texts %q", m.selected, tt.Texts())
	}
}

func TestOnlyAnIdleSessionIsArchived(t *testing.T) {
	core := newFakeCore()
	core.replace(append(core.Sessions(), agent.Snapshot{ID: "kid", ParentID: "s-claude", Title: "Kid", Status: agent.StatusDone}))
	m := NewModel(core)
	m.Select("kid")
	tt := newTester(t, m)
	// An idle child can be archived on its own and returns selection to its parent.
	m.ArchiveSelected()
	tt.Frame()
	if inSnapshotList(core.Sessions(), "kid") || !inSnapshotList(core.ArchivedSessions(), "kid") {
		t.Fatalf("child was not archived: sessions=%+v archived=%+v", core.Sessions(), core.ArchivedSessions())
	}
	if m.selected != "s-claude" {
		t.Fatalf("archiving selected child moved selection to %q, want parent s-claude", m.selected)
	}
	m.Select("s-codex") // at work
	m.ArchiveSelected()
	tt.Frame()
	if len(core.ArchivedSessions()) != 1 || !tt.HasText(locales.ArchiveBusy()) {
		t.Fatalf("archived %+v, texts %q", core.ArchivedSessions(), tt.Texts())
	}
	m.Select("s-claude")
	core.failControls(errors.New("disk full"))
	m.ArchiveSelected()
	tt.Frame()
	if !tt.HasText(locales.ArchiveFailed()) {
		t.Fatalf("texts %q", tt.Texts())
	}
	if menuItem(m.Menu(MenuHooks{Do: func(fn func()) { fn() }}), locales.MenuArchive()) == nil {
		t.Fatal("the Session menu has no Archive")
	}
}

func TestArchivedSessionsAreRestoredFromTheSettings(t *testing.T) {
	r := newSettingsRig(t)
	r.core.archived = []agent.Snapshot{
		{ID: "old", Title: "Old task", Provider: agent.Codex},
		{ID: "old-kid", ParentID: "old", Title: "Old kid", Provider: agent.Claude},
	}
	tt := openSettingsPage(t, r)
	for _, want := range []string{locales.SettingsArchived(), "Old task", "Codex · " + locales.SettingsArchivedAgents("1")} {
		if !tt.HasText(want) {
			t.Errorf("missing %q", want)
		}
	}
	if tt.HasText("Old kid") {
		t.Error("an agent's session is listed on its own")
	}
	if err := tt.Click(locales.SettingsRestore()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !inSnapshotList(r.core.Sessions(), "old") || !inSnapshotList(r.core.Sessions(), "old-kid") {
		t.Fatal("the tree did not come back")
	}
	if !tt.HasText(locales.SettingsRestored("Old task")) || !tt.HasText(locales.SettingsArchivedEmpty()) {
		t.Fatalf("texts %q", tt.Texts())
	}
}

func TestRestoreProblemsAreSaid(t *testing.T) {
	cases := map[error]string{
		fmt.Errorf("%w: git", app.ErrWorktreeNotRestored): locales.SettingsRestoreNoWorktree(),
		errors.New("disk full"):                           locales.SettingsRestoreFailed(),
	}
	for err, want := range cases {
		r := newSettingsRig(t)
		r.core.archived = []agent.Snapshot{{ID: "old", Title: "Old task", Provider: agent.Codex}}
		r.core.unarchiveErr = err
		r.m.restore(r.core.archived[0])
		tt := ui.NewTester(r.m.Root, 1280, 820)
		tt.Advance(time.Second)
		if !tt.HasText(want) {
			t.Errorf("%v: texts %q", err, tt.Texts())
		}
	}
}

func TestAnArchivedSessionsWorktreeSaysWhose(t *testing.T) {
	r := newSettingsRig(t)
	w := wtInfo("/wt/old", false, "Old task")
	w.Archived = true
	r.core.worktrees = []app.WorktreeInfo{w}
	tt := openSettingsPage(t, r)
	if !tt.HasText(locales.SettingsWorktreeArchived("Old task")) || !tt.HasText(locales.SettingsWorktreesClean("1")) {
		t.Fatalf("texts %q", tt.Texts())
	}
}

func TestArchivingRunsOffTheMainThread(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	var jobs, posted []func()
	m.background = func(f func()) { jobs = append(jobs, f) }
	m.post = func(f func()) { posted = append(posted, f) }
	m.ArchiveSelected()
	if len(jobs) != 1 || len(core.ArchivedSessions()) != 0 {
		t.Fatal("archiving ran on the main thread")
	}
	jobs[0]()
	if len(posted) != 1 {
		t.Fatal("the outcome does not come back to the main thread")
	}
	posted[0]()
	if len(core.ArchivedSessions()) != 1 || len(m.toasts) != 1 {
		t.Fatalf("archived %+v, toasts %+v", core.ArchivedSessions(), m.toasts)
	}
}

func TestAnOrphanIsArchivedAndRestoredOnItsOwn(t *testing.T) {
	r := newSettingsRig(t)
	r.core.replace(append(r.core.Sessions(), agent.Snapshot{ID: "orphan", ParentID: "gone", Title: "Orphan"}))
	r.m.Refresh()
	r.m.Select("orphan")
	r.m.ArchiveSelected()
	if !inSnapshotList(r.core.ArchivedSessions(), "orphan") {
		t.Fatal("a session whose parent is gone could not be archived")
	}
	tt := openSettingsPage(t, r)
	if !tt.HasText("Orphan") {
		t.Fatalf("the orphan is not listed to restore: %q", tt.Texts())
	}
}

func TestTheHeaderTitleRenamesTheSession(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	// The header's title, right of the sidebar's row of the same name.
	var title ui.Rect
	for _, a := range named(tt, "Claude task") {
		if a.Bounds.X > title.X {
			title = a.Bounds
		}
	}
	tt.ClickAt(title.X+5, title.Y+5)
	tt.ClickAt(title.X+5, title.Y+5) // a double click edits it
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("Login refactor")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if s, _ := m.Selected(); s.Title != "Login refactor" {
		t.Fatalf("title = %q", s.Title)
	}
}

func TestAFailedRenameSaysSo(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	core.failControls(errors.New("gone"))
	tt := newTester(t, m)
	var title ui.Rect
	for _, a := range named(tt, "Claude task") {
		if a.Bounds.X > title.X {
			title = a.Bounds
		}
	}
	tt.ClickAt(title.X+5, title.Y+5)
	tt.ClickAt(title.X+5, title.Y+5)
	tt.Type("X")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	if !tt.HasText(locales.RenameFailed()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}

func TestHeaderPencilButtonRenamesSessionAndEscapeCancels(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	// Clicking the pencil icon opens the inline rename input with the current title.
	if err := tt.Click(locales.SlashRename()); err != nil {
		t.Fatalf("click header rename pencil: %v", err)
	}
	tt.Frame()
	if m.renamingSessionID == "" {
		t.Fatal("expected inline header rename mode after clicking pencil")
	}

	// Escape cancels without changing the title.
	m.renameSessionText = "Abandoned title"
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if m.renamingSessionID != "" {
		t.Fatal("expected Escape to exit header rename mode")
	}
	if s, _ := m.Selected(); s.Title != "Claude task" {
		t.Fatalf("title after cancel = %q, want Claude task", s.Title)
	}

	// Click pencil again, update text, and save via the check button.
	if err := tt.Click(locales.SlashRename()); err != nil {
		t.Fatalf("click header rename pencil again: %v", err)
	}
	tt.Frame()
	m.renameSessionText = "Checkout fix"
	if err := tt.Click(locales.WfCanvasSave()); err != nil {
		t.Fatalf("click save rename: %v", err)
	}
	tt.Frame()
	if s, _ := m.Selected(); s.Title != "Checkout fix" {
		t.Fatalf("title after save = %q, want Checkout fix", s.Title)
	}
}
