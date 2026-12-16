package view

import (
	"strconv"

	"github.com/egoist/mygo"

	"agent-desk/locales"
)

// The window's commands, which the menu bar and its shortcuts run. Each
// runs on the main thread.

// NewSession opens the new-session dialog.
func (m *Model) NewSession() { m.openNewSession() }

// StopSelected stops the selected session's running turn, while it shows.
func (m *Model) StopSelected() {
	s, ok := m.Selected()
	if !ok || !s.AtWork() || m.pageOpen() {
		return
	}
	if err := m.core.Interrupt(s.ID); err != nil {
		m.sendFailure = err.Error()
	}
}

// SelectAdjacent selects the session delta rows away in the sidebar, the
// first or last one when none is selected.
func (m *Model) SelectAdjacent(delta int) {
	rows := m.shownRows()
	if len(rows) == 0 {
		return
	}
	at := -1
	for i, r := range rows {
		if r.ID == m.selected {
			at = i
		}
	}
	next := at + delta
	if at < 0 && delta < 0 {
		next = len(rows) - 1
	}
	m.showSession()
	m.Select(rows[min(max(next, 0), len(rows)-1)].ID)
}

// SelectIndex jumps to the idx-th visible session in the sidebar (0-based,
// bound to Cmd+1..9).
func (m *Model) SelectIndex(idx int) {
	rows := m.shownRows()
	if idx < 0 || idx >= len(rows) {
		return
	}
	m.showSession()
	m.Select(rows[idx].ID)
}

// SelectPreviousSession switches back to the previously viewed session (Ctrl+Tab).
func (m *Model) SelectPreviousSession() {
	if m.prevSelected == "" || m.prevSelected == m.selected {
		return
	}
	if _, ok := m.session(m.prevSelected); !ok {
		return
	}
	m.showSession()
	m.Select(m.prevSelected)
}

// OpenSession selects a session and shows it, as a notification's click
// does.
func (m *Model) OpenSession(id string) {
	m.Refresh()
	m.showSession()
	m.inboxOpen = false
	m.Select(id)
}

// pageOpen reports whether a page hides the session.
func (m *Model) pageOpen() bool {
	return m.settingsOpen || m.overviewOpen || m.wfCanvas.open || m.discussion.open || m.squads.open || m.taskBoard.open || m.todos.open
}

// showSession closes the page over the session, if any.
func (m *Model) showSession() {
	m.settingsOpen, m.overviewOpen, m.wfCanvas.open, m.discussion.open, m.squads.open, m.taskBoard.open, m.todos.open = false, false, false, false, false, false, false
}

// ToggleInbox shows or hides the actions waiting in every session.
func (m *Model) ToggleInbox() { m.inboxOpen = !m.inboxOpen }

// ToggleSidebar shows or hides the sessions.
func (m *Model) ToggleSidebar() { m.sidebarOpen = !m.sidebarOpen }

// TogglePanel shows or hides the quota and changes.
func (m *Model) TogglePanel() { m.panelOpen = !m.panelOpen }

// MenuHooks connect the menu bar to the window.
type MenuHooks struct {
	// Do runs fn on the main thread with the window showing, then draws a
	// frame.
	Do func(fn func())
	// Dev adds the inspector, for development builds.
	Dev bool
}

// Menu is the menu bar, in the language shown now.
func (m *Model) Menu(h MenuHooks) []*mygo.MenuItem {
	run := func(fn func()) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) { h.Do(fn) }
	}
	view := []*mygo.MenuItem{
		{Label: locales.MenuToggleSidebar(), Accelerator: "CmdOrCtrl+B", Click: run(m.ToggleSidebar)},
		{Label: locales.MenuTogglePanel(), Accelerator: "Alt+CmdOrCtrl+B", Click: run(m.TogglePanel)},
		{Label: locales.MenuToggleSplit(), Accelerator: "CmdOrCtrl+\\", Click: run(m.ToggleSplit)},
		{Label: locales.MenuToggleTerminal(), Accelerator: "CmdOrCtrl+J", Click: run(m.ToggleTerminal)},
		{Label: locales.MenuGitTree(), Accelerator: "Shift+CmdOrCtrl+G", Click: run(m.OpenGitTree)},
		mygo.Separator(),
		{Role: mygo.RoleToggleFullScreen},
		mygo.Separator(),
		{Label: locales.MenuPalette(), Accelerator: "CmdOrCtrl+K", Click: run(m.OpenPalette)},
		{Label: locales.MenuFind(), Accelerator: "CmdOrCtrl+F", Click: run(m.OpenFind)},
		{Label: locales.GlobalSearchOpen(), Accelerator: "Alt+CmdOrCtrl+F", Click: run(m.OpenGlobalSearch)},
		{Label: locales.CodeSearchOpen(), Accelerator: "Shift+CmdOrCtrl+F", Click: run(m.OpenCodeSearch)},
		{Label: locales.MenuShortcuts(), Accelerator: "CmdOrCtrl+/", Click: run(m.OpenShortcuts)},
		{Label: locales.OnboardingMenu(), Click: run(m.OpenOnboarding)},
	}
	if h.Dev {
		view = append(view, &mygo.MenuItem{Role: mygo.RoleToggleDevTools})
	}
	sessionSub := []*mygo.MenuItem{
		{Label: locales.MenuStop(), Accelerator: "CmdOrCtrl+.", Click: run(m.StopSelected)},
		{Label: locales.MenuApproveNext(), Accelerator: "Shift+CmdOrCtrl+Y", Click: run(m.ApproveNext)},
		{Label: locales.MenuDenyNext(), Accelerator: "Shift+CmdOrCtrl+N", Click: run(m.DenyNext)},
		mygo.Separator(),
		{Label: locales.MenuPreviousSession(), Accelerator: "Alt+CmdOrCtrl+Up", Click: run(func() { m.SelectAdjacent(-1) })},
		{Label: locales.MenuNextSession(), Accelerator: "Alt+CmdOrCtrl+Down", Click: run(func() { m.SelectAdjacent(1) })},
		{Label: locales.CmdLastSession(), Accelerator: "Ctrl+Tab", Click: run(m.SelectPreviousSession)},
		mygo.Separator(),
		{Label: locales.MenuInbox(), Accelerator: "Shift+CmdOrCtrl+I", Click: run(m.ToggleInbox)},
		{Label: locales.MenuOverview(), Accelerator: "Shift+CmdOrCtrl+O", Click: run(m.OpenOverview)},
		mygo.Separator(),
		{Label: locales.MenuArchive(), Click: run(m.ArchiveSelected)},
		mygo.Separator(),
	}
	for i := range 9 {
		idx := i
		n := strconv.Itoa(i + 1)
		sessionSub = append(sessionSub, &mygo.MenuItem{
			Label:       locales.MenuSessionNumber(n),
			Accelerator: "CmdOrCtrl+" + n,
			Click:       run(func() { m.SelectIndex(idx) }),
		})
	}
	return []*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			mygo.Separator(),
			{Label: locales.MenuSettings(), Accelerator: "CmdOrCtrl+,", Click: run(m.OpenSettings)},
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide}, {Role: mygo.RoleHideOthers}, {Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Label: locales.MenuFile(), Submenu: []*mygo.MenuItem{
			{Label: locales.MenuNewSession(), Accelerator: "CmdOrCtrl+N", Click: run(m.NewSession)},
			mygo.Separator(),
			{Role: mygo.RoleClose},
		}},
		{Role: mygo.RoleEditMenu},
		{Label: locales.MenuSession(), Submenu: sessionSub},
		{Label: locales.MenuView(), Submenu: view},
		{Role: mygo.RoleWindowMenu},
	}
}
