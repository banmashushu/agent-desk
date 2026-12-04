package view

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// menuItem finds the item labelled label in a menu template.
func menuItem(items []*mygo.MenuItem, label string) *mygo.MenuItem {
	for _, it := range items {
		if it.Label == label {
			return it
		}
		if found := menuItem(it.Submenu, label); found != nil {
			return found
		}
	}
	return nil
}

func choose(t *testing.T, items []*mygo.MenuItem, label string) {
	t.Helper()
	it := menuItem(items, label)
	if it == nil || it.Click == nil {
		t.Fatalf("no menu item %q", label)
	}
	it.Click(it, nil)
}

func TestTheMenuRunsTheWindowsCommands(t *testing.T) {
	r := newSettingsRig(t)
	m := r.m
	ran := 0
	items := m.Menu(MenuHooks{Do: func(fn func()) { ran++; fn() }})
	accels := map[string]string{
		locales.MenuSettings(): "CmdOrCtrl+,", locales.MenuNewSession(): "CmdOrCtrl+N", locales.MenuStop(): "CmdOrCtrl+.",
		locales.MenuInbox(): "Shift+CmdOrCtrl+I", locales.MenuToggleSidebar(): "CmdOrCtrl+B",
	}
	for label, want := range accels {
		if it := menuItem(items, label); it == nil || it.Accelerator != want {
			t.Errorf("%q: %+v", label, it)
		}
	}
	choose(t, items, locales.MenuSettings())
	if !m.settingsOpen {
		t.Fatal("Settings… opened nothing")
	}
	choose(t, items, locales.MenuNewSession())
	if !m.newSession.open {
		t.Fatal("New Session opened no dialog")
	}
	m.newSession.open = false
	m.CloseSettings()
	choose(t, items, locales.MenuInbox())
	choose(t, items, locales.MenuToggleSidebar())
	choose(t, items, locales.MenuTogglePanel())
	if !m.inboxOpen || m.sidebarOpen || m.panelOpen || m.settingsOpen {
		t.Fatalf("inbox %v sidebar %v panel %v settings %v", m.inboxOpen, m.sidebarOpen, m.panelOpen, m.settingsOpen)
	}
	if ran != 5 {
		t.Fatalf("menu items ran %d times through the window", ran)
	}
	if menuItem(items, "") == nil || menuItem(m.Menu(MenuHooks{Do: func(func()) {}, Dev: true}), "") == nil {
		t.Fatal("roles keep their own labels")
	}
}

func TestMoveBetweenSessionsInSidebarOrder(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	core.replace(append(sessions, agent.Snapshot{ID: "kid", ParentID: "s-claude", Title: "Kid"}))
	m := NewModel(core)
	m.childTreeOverride["s-claude"] = true
	items := m.Menu(MenuHooks{Do: func(fn func()) { fn() }})
	next, prev := locales.MenuNextSession(), locales.MenuPreviousSession()
	choose(t, items, next)
	if m.selected != "kid" {
		t.Fatalf("after the first session comes its child, got %q", m.selected)
	}
	choose(t, items, next)
	choose(t, items, next) // stays at the last
	if m.selected != "s-codex" {
		t.Fatalf("selected %q", m.selected)
	}
	choose(t, items, prev)
	if m.selected != "kid" {
		t.Fatalf("selected %q", m.selected)
	}
	m.selected = ""
	choose(t, items, prev)
	if m.selected != "s-codex" {
		t.Fatalf("with none selected, previous is the last: %q", m.selected)
	}
	empty := NewModel(&fakeCore{})
	empty.SelectAdjacent(1) // nothing to select
}

func TestStopEndsTheSelectedTurnOnly(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.StopSelected() // the selected Claude session is done
	m.Select("s-codex")
	m.StopSelected()
	if got := core.control().interrupts; len(got) != 1 || got[0] != "s-codex" {
		t.Fatalf("interrupts = %v", got)
	}
	core.failControls(errors.New("gone"))
	m.StopSelected()
	if m.sendFailure != "gone" {
		t.Fatalf("failure = %q", m.sendFailure)
	}
	m.sendFailure = ""
	m.settingsOpen = true
	m.StopSelected() // the session is hidden behind the settings
	if m.sendFailure != "" {
		t.Fatal("stopped a session the settings hide")
	}
}

func TestOpenSessionShowsIt(t *testing.T) {
	r := newSettingsRig(t)
	r.m.OpenSettings()
	r.m.inboxOpen = true
	r.m.OpenSession("s-codex")
	if r.m.selected != "s-codex" || r.m.settingsOpen || r.m.inboxOpen {
		t.Fatalf("selected %q settings %v inbox %v", r.m.selected, r.m.settingsOpen, r.m.inboxOpen)
	}
}

func TestNewSessionWhileOneIsBeingMadeKeepsIt(t *testing.T) {
	m := NewModel(newFakeCore())
	m.home = t.TempDir()
	m.openNewSession()
	m.newSession.worktree, m.newSession.creating, m.newSession.open = true, true, false
	m.NewSession()
	if !m.newSession.open || !m.newSession.creating || !m.newSession.worktree {
		t.Fatalf("form = %+v", m.newSession)
	}
}

func TestEscapeClosesTheDialogOverTheSettingsFirst(t *testing.T) {
	r := newSettingsRig(t)
	r.m.home = t.TempDir()
	r.m.OpenSettings()
	r.m.envDlg.open = true
	tt := newTester(t, r.m)
	tt.Advance(time.Second)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !r.m.settingsOpen {
		t.Fatal("Escape closed the settings under the dialog")
	}
}
