package view

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

const (
	titleBarHeight  = 38
	titleBarPadding = 12
	trafficLightEnd = 80
)

// WindowOptions returns the options of the main window showing m.
func WindowOptions(m *Model) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:                locales.AppName(),
		Width:                1440,
		Height:               920,
		MinWidth:             960,
		MinHeight:            640,
		StateKey:             "main-v2",
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: 12, Y: 12},
		Vibrancy:             mygo.VibrancySidebar,
		BackgroundColor:      "light-dark(#f3f5f8, #101216)",
		Content:              ui.View(m.Root),
	}
}

// Root builds the whole window: title bar, sessions, transcript and the side
// panel.
func (m *Model) Root(c *ui.Context) {
	m.appearanceTheme().Apply(c)
	tk := theme.TokensOf(c)
	// Toasts noted outside the build are queued before the host is built, so
	// it shows them in this very frame.
	m.showPendingToast(c)
	m.showResultToast(c)
	m.showToasts(c)
	page := ui.Column(c).Fill()
	if !c.Vibrancy() {
		page.Background(tk.BgLayout)
	}
	page.Children(func() {
		m.titleBar(c, tk)
		ui.Row(c).Grow(1).Basis(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			m.sidebar(c, tk)
			if m.settingsOpen && m.settings.hooks != nil {
				m.settingsPage(c, tk)
				return
			}
			if m.overviewOpen {
				m.overviewPage(c, tk)
				return
			}
			if m.wfCanvas.open {
				m.workflowCanvasPage(c, tk)
				return
			}
			if m.discussion.open {
				m.discussionPage(c, tk)
				return
			}
			if m.squads.open {
				m.squadsPage(c, tk)
				return
			}
			if m.taskBoard.open {
				m.taskBoardPage(c, tk)
				return
			}
			if m.todos.open {
				m.todosPage(c, tk)
				return
			}
			m.contentCard(c, tk)
			m.splitCard(c, tk)
			m.sidePanel(c, tk)
		})
		m.statusBar(c, tk)
		feedback.ToastHost(c, feedback.ToastHostProps{})
		m.quotaModal(c, tk) // under the reset card's confirmation
		m.confirmDialog(c, tk)
		m.importModal(c, tk)
		m.envModal(c, tk)
		m.inboxDrawer(c, tk)
		m.mergeDialog(c, tk)
		m.mergeConflictDialog(c, tk)
		m.diffModal(c, tk)
		m.wfRunDiffModal(c, tk)
		m.wfLaunchModal(c, tk)
		m.wfRerunModal(c, tk)
		m.codePreviewModal(c, tk)
		m.codeSearchModal(c, tk)
		m.globalSearchModal(c, tk)
		m.changelogModal(c, tk)
		m.mcpModal(c, tk)
		m.skillsModal(c, tk)
		m.automationsModal(c, tk)
		m.memoryModal(c, tk)
		m.webPreviewAuthModal(c, tk)
		m.analyticsModal(c, tk)
		m.revertConfirmDialog(c, tk)
		m.checkpointConfirmDialog(c, tk)
		m.paletteModal(c, tk)
		m.prModal(c, tk)
		m.githubModal(c, tk)
		m.arenaModal(c, tk)
		m.gitTreeModal(c, tk)
		m.gitTagDeleteConfirmModal(c, tk)
		m.handoffModal(c, tk)
		m.rulesModal(c, tk)
		m.shortcutsModal(c, tk)
		m.onboardingModal(c, tk)
		m.snippetsModal(c, tk)
		m.pastePreviewModal(c, tk)
		m.imagePreviewModal(c, tk)
		m.artifactPreviewModal(c, tk)
		m.backgroundTaskModal(c, tk)
		m.companionModal(c, tk)
		m.todosPasteModal(c, tk)
		m.todosSlackSettingsModal(c, tk)
		m.chromeLivePreviewOverlay(c, tk)
	})
}

func (m *Model) titleBar(c *ui.Context, tk *theme.Tokens) {
	bar := c.TitleBar()
	height := float32(titleBarHeight)
	if bar.Height > 0 {
		height = bar.Height
	}
	inset := float32(0)
	if bar.Left > 0 {
		inset = max(bar.Left+8, trafficLightEnd) - titleBarPadding
	}
	ui.Row(c).Height(height).Shrink(0).AlignItems(ui.Center).Gap(8).
		Padding(0, bar.Right+titleBarPadding, 0, titleBarPadding+inset).DragWindow().Children(func() {
		sidebarIcon := lucide.PanelLeftClose()
		if !m.sidebarOpen {
			sidebarIcon = lucide.PanelLeftOpen()
		}
		if action.ActionIcon(c, sidebarIcon, small(locales.TitleBarToggleSidebar())).Clicked() {
			m.sidebarOpen = !m.sidebarOpen
		}
		ui.Text(c, m.windowTitle()).Grow(1).FontSize(tk.FontSize).FontWeight(500).TextColor(tk.TextSecondary).SingleLine()
		m.pageButtons(c)
		panelIcon := lucide.PanelRightClose()
		if !m.panelOpen {
			panelIcon = lucide.PanelRightOpen()
		}
		if action.ActionIcon(c, panelIcon, small(locales.TitleBarTogglePanel())).Clicked() {
			m.panelOpen = !m.panelOpen
		}
	})
}

// windowTitle names what the window shows: a page, or the selected session's
// project workspace breadcrumb (avoiding duplicating the session title shown
// directly below in sessionHeader).
func (m *Model) windowTitle() string {
	switch {
	case m.settingsOpen:
		return locales.SettingsTitle()
	case m.overviewOpen:
		return locales.OverviewTitle()
	case m.wfCanvas.open:
		return locales.WfCanvasTitle()
	case m.discussion.open:
		return locales.DiscussionTitle()
	case m.squads.open:
		return locales.SquadsTitle()
	case m.taskBoard.open:
		return locales.TasksBoardTitle()
	case m.todos.open:
		return locales.TodosPageTitle()
	}
	if s, ok := m.Selected(); ok {
		if proj := projectOf(s); proj != "" && proj != "." {
			name := m.projectDisplayName(proj)
			if branch, _, _ := m.liveBranchInfo(s); branch != "" {
				return name + "  /  " + branch
			}
			return name
		}
		return sessionTitle(s)
	}
	return locales.AppName()
}

// SetNewBuildReady toggles the title-bar Relaunch pill when a newer binary is
// detected on disk (great for self-hosted agent-desk development).
func (m *Model) SetNewBuildReady(ready bool) {
	m.newBuildReady = ready
}

// SetComputerControlActive toggles the title-bar emergency stop pill while an
// agent is controlling a desktop application via Computer Use.
func (m *Model) SetComputerControlActive(active bool, bundleID string) {
	m.computerActive = active
	m.computerActiveApp = bundleID
}

// pageButtons keep only essential window/workspace controls in the title bar
// (Command Palette, Split View, Approvals Inbox); feature hubs live cleanly in
// the left sidebar navigation rail like Codex Desktop.
func (m *Model) pageButtons(c *ui.Context) {
	if m.computerActive && m.settings.hooks != nil && m.settings.hooks.Automation.EmergencyStop != nil {
		tk := theme.TokensOf(c)
		appLabel := m.computerActiveApp
		if appLabel == "" {
			appLabel = "Desktop"
		}
		label := locales.ComputerControlActive(appLabel)
		pill := ui.ButtonBase(c).Label(label).Row().Height(24).Padding(0, 8).Gap(5).
			AlignItems(ui.Center).Radius(12).Background(tk.Error).TextColor(tk.BgContainer).
			Cursor(ui.CursorPointer).Shrink(0)
		pill.Children(func() {
			ui.Icon(c, lucide.Square()).FontSize(10).Shrink(0)
			ui.Text(c, label).FontSize(11).FontWeight(600).SingleLine()
		})
		if pill.Clicked() {
			m.settings.hooks.Automation.EmergencyStop()
			m.computerActive = false
			m.computerActiveApp = ""
			m.toasts = append(m.toasts, feedback.ToastProps{Title: locales.ComputerEmergencyStopped(), Type: feedback.ToastWarning})
		}
	}
	if m.newBuildReady && m.settings.hooks != nil && m.settings.hooks.Relaunch != nil {
		tk := theme.TokensOf(c)
		pill := ui.ButtonBase(c).Label(locales.AppNewBuildReady()).Row().Height(24).Padding(0, 8).Gap(5).
			AlignItems(ui.Center).Radius(12).Background(tk.Primary).TextColor(tk.BgContainer).
			Cursor(ui.CursorPointer).Shrink(0)
		pill.Children(func() {
			ui.Icon(c, lucide.RotateCw()).FontSize(11).Shrink(0)
			ui.Text(c, locales.AppNewBuildReady()).FontSize(11).FontWeight(500).SingleLine()
		})
		if pill.Clicked() {
			m.settings.hooks.Relaunch()
		}
	}
	if action.ActionIcon(c, lucide.Search(), small(locales.PaletteTitle())).Label(locales.PaletteTitle()).Clicked() {
		m.OpenPalette()
	}
	if action.ActionIcon(c, lucide.Columns2(), small(locales.MenuToggleSplit())).Label(locales.MenuToggleSplit()).Clicked() {
		m.ToggleSplit()
	}
	m.inboxButton(c)
}

// showPendingToast shows a failure the composer recorded outside the build.
func (m *Model) showPendingToast(c *ui.Context) {
	if m.sendFailure == "" {
		return
	}
	feedback.ShowToast(c, feedback.ToastProps{
		Title:       locales.ComposerSendFailed(),
		Description: m.sendFailure,
		Type:        feedback.ToastError,
	})
	m.sendFailure = ""
}

func small(title string) action.ActionIconProps {
	return action.ActionIconProps{Size: theme.Small, Title: title}
}
