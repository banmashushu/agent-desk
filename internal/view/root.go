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
		Width:                1280,
		Height:               820,
		MinWidth:             960,
		MinHeight:            600,
		StateKey:             "main",
		TitleBarStyle:        mygo.TitleBarHidden,
		TrafficLightPosition: &mygo.Point{X: 12, Y: 12},
		Vibrancy:             mygo.VibrancySidebar,
		BackgroundColor:      "light-dark(#f8f8f8, #000000)",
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
			m.contentCard(c, tk)
			m.splitCard(c, tk)
			m.sidePanel(c, tk)
		})
		feedback.ToastHost(c, feedback.ToastHostProps{})
		m.quotaModal(c, tk) // under the reset card's confirmation
		m.confirmDialog(c, tk)
		m.newSessionDialog(c, tk)
		m.importModal(c, tk)
		m.envModal(c, tk)
		m.inboxDrawer(c, tk)
		m.mergeDialog(c, tk)
		m.mergeConflictDialog(c, tk)
		m.diffModal(c, tk)
		m.codePreviewModal(c, tk)
		m.codeSearchModal(c, tk)
		m.mcpModal(c, tk)
		m.automationsModal(c, tk)
		m.analyticsModal(c, tk)
		m.revertConfirmDialog(c, tk)
		m.checkpointConfirmDialog(c, tk)
		m.paletteModal(c, tk)
		m.prModal(c, tk)
		m.githubModal(c, tk)
		m.arenaModal(c, tk)
		m.gitTreeModal(c, tk)
		m.handoffModal(c, tk)
		m.rulesModal(c, tk)
		m.shortcutsModal(c, tk)
		m.snippetsModal(c, tk)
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

// windowTitle names what the window shows: a page, or the session.
func (m *Model) windowTitle() string {
	switch {
	case m.settingsOpen:
		return locales.SettingsTitle()
	case m.overviewOpen:
		return locales.OverviewTitle()
	case m.wfCanvas.open:
		return locales.WfCanvasTitle()
	}
	if s, ok := m.Selected(); ok {
		return sessionTitle(s)
	}
	return locales.AppName()
}

// pageButtons open and close the palette, overview, inbox and settings.
func (m *Model) pageButtons(c *ui.Context) {
	if action.ActionIcon(c, lucide.Search(), small(locales.PaletteTitle())).Label(locales.PaletteTitle()).Clicked() {
		m.OpenPalette()
	}
	if action.ActionIcon(c, lucide.Columns2(), small(locales.MenuToggleSplit())).Label(locales.MenuToggleSplit()).Clicked() {
		m.ToggleSplit()
	}
	if action.ActionIcon(c, lucide.Workflow(), small(locales.WfCanvasOpen())).Label(locales.WfCanvasOpen()).Clicked() {
		if m.wfCanvas.open {
			m.wfCanvas.open = false
		} else {
			m.OpenWorkflowCanvas()
		}
	}
	if action.ActionIcon(c, lucide.Plug(), small(locales.McpManagerOpen())).Label(locales.McpManagerOpen()).Clicked() {
		m.OpenMCPManager()
	}
	if action.ActionIcon(c, lucide.Clock(), small(locales.AutomationsTitle())).Label(locales.AutomationsTitle()).Clicked() {
		m.OpenAutomations()
	}
	if action.ActionIcon(c, lucide.BarChart3(), small(locales.AnalyticsTitle())).Label(locales.AnalyticsTitle()).Clicked() {
		m.OpenAnalytics()
	}
	if action.ActionIcon(c, lucide.Network(), small(locales.OverviewTitle())).Clicked() {
		if m.overviewOpen {
			m.overviewOpen = false
		} else {
			m.OpenOverview()
		}
	}
	m.inboxButton(c)
	if m.settings.hooks != nil && action.ActionIcon(c, lucide.Settings(), small(locales.SettingsTitle())).Clicked() {
		if m.settingsOpen {
			m.CloseSettings()
		} else {
			m.OpenSettings()
		}
	}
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
