package view

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/changes"
	"agent-desk/internal/daemon"
	"agent-desk/locales"
)

// DaemonHooks lets the desktop runtime wire independent Agent Host Daemon
// start/stop/status controls into the global bottom status bar.
type DaemonHooks struct {
	Start func() (daemon.Status, error)
	Stop  func() error
}

// SetDaemonHooks attaches daemon lifecycle callbacks to the view model.
func (m *Model) SetDaemonHooks(h DaemonHooks) {
	m.daemonHooks = &h
}

// SetDaemonStatus updates the live daemon indicator rendered in the status bar.
func (m *Model) SetDaemonStatus(st daemon.Status) {
	m.daemonStatus = st
}

// SetDaemonAttached marks the UI as transparently attached to an external
// Agent Host Daemon via CoreProxy.
func (m *Model) SetDaemonAttached(attached bool) {
	m.daemonAttached = attached
}

const statusBarHeight = 28

type statusBarKey string

// statusBar renders a compact Antumi-inspired global footer bar across the
// bottom of the window: Settings & Shortcuts on the left, live multi-engine
// quota progress bars in the center (opening the full quota modal on click),
// and quick Changes / Branch / Terminal workspace toggles on the right.
func (m *Model) statusBar(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Shrink(0).Children(func() {
		ui.Box(c).Height(1).Background(tk.BorderSecondary)
		ui.Row(c).Height(statusBarHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).
			Background(tk.BgContainer).Children(func() {
			// Left cluster: quick Settings & Keyboard Shortcuts buttons.
			ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
				if m.settings.hooks != nil {
					if statusBarIconButton(c.Key(statusBarKey("settings")), tk, lucide.Settings(), locales.StatusBarSettings(), m.settingsOpen) {
						if m.settingsOpen {
							m.CloseSettings()
						} else {
							m.OpenSettings()
						}
					}
				}
				if statusBarIconButton(c.Key(statusBarKey("shortcuts")), tk, lucide.Keyboard(), locales.StatusBarShortcuts(), m.shortcutsOpen) {
					m.shortcutsOpen = !m.shortcutsOpen
				}
				if m.daemonHooks != nil || m.daemonStatus.Running {
					m.statusBarDaemon(c, tk)
				}
			})

			ui.Box(c).Width(1).Height(12).Background(tk.BorderSecondary).Shrink(0)

			// Center cluster: live multi-engine quota strip with mini progress bars.
			m.statusBarQuota(c, tk)

			// Right cluster: Changes / Branch / Terminal quick toggles for active session.
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				if s, ok := m.Selected(); ok && !m.pageOpen() {
					changeCount := 0
					if res := m.core.Changes(s); res.State == changes.Ready {
						changeCount = len(res.Changes.Files)
					}
					changesLabel := locales.PanelTabChanges()
					if changeCount > 0 {
						changesLabel += " " + strconv.Itoa(changeCount)
					}
					if statusBarPill(c.Key(statusBarKey("changes")), tk, lucide.GitCommitHorizontal(), changesLabel, m.panelOpen && m.fileTree.tab == panelTabChanges, false) {
						m.togglePanelTab(panelTabChanges)
					}
					if branch, ahead, behind := m.liveBranchInfo(s); branch != "" {
						branchLabel := branch
						if ahead > 0 {
							branchLabel += " ↑" + strconv.Itoa(ahead)
						}
						if behind > 0 {
							branchLabel += " ↓" + strconv.Itoa(behind)
						}
						if statusBarPill(c.Key(statusBarKey("branch")), tk, lucide.GitBranch(), branchLabel, m.panelOpen && m.fileTree.tab == panelTabBranch, true) {
							m.togglePanelTab(panelTabBranch)
						}
					}
					if statusBarPill(c.Key(statusBarKey("terminal")), tk, lucide.SquareTerminal(), locales.StatusBarTerminal(), m.termOpen, false) {
						m.ToggleTerminal()
					}
				}
			})
		})
	})
}

func (m *Model) togglePanelTab(tab int) {
	if m.panelOpen && m.fileTree.tab == tab {
		m.panelOpen = false
		return
	}
	m.fileTree.tab = tab
	m.panelOpen = true
}

func (m *Model) statusBarQuota(c *ui.Context, tk *theme.Tokens) {
	row := ui.ButtonBase(c.Key(statusBarKey("quota"))).Label(locales.QuotaShow()).
		Row().Grow(1).MinWidth(0).Height(22).Padding(0, 6).Gap(8).
		AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillQuaternary)
	}
	row.Children(func() {
		ui.Icon(c, lucide.Gauge()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, locales.PanelQuota()).FontSize(11).FontWeight(500).TextColor(tk.TextSecondary).SingleLine().Shrink(0)
		highs := highestUse(m.quotas)
		if len(highs) == 0 {
			ui.Text(c, locales.PanelQuotaPending()).FontSize(11).TextColor(tk.TextDescription).SingleLine()
			return
		}
		ui.Row(c).Gap(10).AlignItems(ui.Center).Grow(1).MinWidth(0).Clip().Children(func() {
			for _, h := range highs {
				m.statusBarQuotaItem(c.Key(statusBarKey("q:"+string(h.provider))), tk, h)
			}
		})
	})
	if row.Clicked() {
		m.quotaOpen = true
	}
}

func (m *Model) statusBarQuotaItem(c *ui.Context, tk *theme.Tokens, h providerUse) {
	barColor := tk.Success
	textColor := tk.TextSecondary
	switch {
	case h.used >= 90:
		barColor = tk.Error
		textColor = tk.ErrorText
	case h.used >= 75:
		barColor = tk.Warning
		textColor = tk.WarningText
	}
	const trackW = float32(34)
	fillW := float32(h.used/100) * trackW
	if fillW < 2 && h.used > 0 {
		fillW = 2
	}
	if fillW > trackW {
		fillW = trackW
	}
	ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, locales.QuotaHighest(providerName(h.provider), strconv.Itoa(int(h.used)))).
			FontSize(11).TextColor(textColor).SingleLine().Shrink(0)
		ui.Box(c).Width(trackW).Height(5).Radius(3).Background(tk.FillTertiary).Clip().Shrink(0).Children(func() {
			if fillW > 0 {
				ui.Box(c).Width(fillW).Height(5).Radius(3).Background(barColor)
			}
		})
	})
}

func statusBarIconButton(c *ui.Context, tk *theme.Tokens, icon *ui.SVG, label string, active bool) bool {
	btn := ui.ButtonBase(c).Label(label).Row().Height(22).Padding(0, 6).Gap(4).
		AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if active {
		btn.Background(tk.FillSecondary)
	} else if btn.Hovered() {
		btn.Background(tk.FillQuaternary)
	}
	col := tk.TextDescription
	if active {
		col = tk.Text
	}
	btn.Children(func() {
		ui.Icon(c, icon).FontSize(12).TextColor(col).Shrink(0)
	})
	return btn.Clicked()
}

func statusBarPill(c *ui.Context, tk *theme.Tokens, icon *ui.SVG, label string, active, mono bool) bool {
	btn := ui.ButtonBase(c).Label(label).Row().Height(22).Padding(0, 7).Gap(4).
		AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
	if active {
		btn.Background(tk.PrimaryBg)
	} else if btn.Hovered() {
		btn.Background(tk.FillQuaternary)
	}
	col := tk.TextSecondary
	if active {
		col = tk.PrimaryText
	}
	btn.Children(func() {
		ui.Icon(c, icon).FontSize(11).TextColor(col).Shrink(0)
		t := ui.Text(c, label).FontSize(11).TextColor(col).SingleLine().MaxWidth(150)
		if mono {
			t.Font("monospace")
		}
		if active {
			t.FontWeight(500)
		}
	})
	return btn.Clicked()
}

func (m *Model) statusBarDaemon(c *ui.Context, tk *theme.Tokens) {
	st := m.daemonStatus
	label := locales.DaemonStatusOffline()
	tip := locales.DaemonTooltipOffline()
	dotColor := tk.TextTertiary
	if st.Running {
		label = locales.DaemonStatusOnline()
		if m.daemonAttached {
			label = locales.DaemonAttachedBadge()
		} else if st.ActiveSessions > 0 {
			label += " · " + strconv.Itoa(st.ActiveSessions)
		}
		tip = locales.DaemonTooltipOnline(strconv.Itoa(st.PID), strconv.Itoa(st.ActiveSessions))
		dotColor = tk.Success
	}
	trigger := ui.ButtonBase(c.Key(statusBarKey("daemon"))).Label(label).
		Row().Height(22).Padding(0, 7).Gap(5).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
	if trigger.Hovered() || m.daemonMenuOpen {
		trigger.Background(tk.FillQuaternary)
	}
	trigger.Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(dotColor).Shrink(0)
		ui.Text(c, label).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
	})
	overlay.Tooltip(c, trigger, tip, overlay.TooltipProps{})
	if m.daemonHooks == nil {
		return
	}
	overlay.Popover(c.Key(statusBarKey("daemon-pop")), trigger, &m.daemonMenuOpen, overlay.PopoverProps{Placement: overlay.Top}, func() {
		ui.Column(c).Width(240).Gap(6).Children(func() {
			if st.Running {
				ui.Text(c, locales.DaemonMenuStatus(
					strconv.Itoa(st.PID),
					strconv.Itoa(st.ActiveSessions),
					strconv.Itoa(st.TotalSessions),
				)).FontSize(11).TextColor(tk.TextSecondary).Padding(2, 6)
				if m.daemonHooks.Stop != nil && plusMenuItem(c.Key(statusBarKey("daemon-stop")), tk, lucide.Square(), locales.DaemonMenuStop()) {
					m.daemonMenuOpen = false
					m.runDaemonAction(false)
				}
			} else {
				ui.Text(c, locales.DaemonTooltipOffline()).FontSize(11).TextColor(tk.TextDescription).Padding(2, 6)
				if m.daemonHooks.Start != nil && plusMenuItem(c.Key(statusBarKey("daemon-start")), tk, lucide.Play(), locales.DaemonMenuStart()) {
					m.daemonMenuOpen = false
					m.runDaemonAction(true)
				}
			}
		})
	})
}

func (m *Model) runDaemonAction(start bool) {
	if m.daemonBusy || m.daemonHooks == nil {
		return
	}
	m.daemonBusy = true
	run := func() (daemon.Status, error) {
		if start {
			return m.daemonHooks.Start()
		}
		return daemon.Status{}, m.daemonHooks.Stop()
	}
	finish := func(st daemon.Status, err error) {
		m.daemonBusy = false
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.DaemonActionFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.daemonStatus = st
		if start {
			m.toast(feedback.ToastProps{Title: locales.DaemonStartedToast(strconv.Itoa(st.PID)), Type: feedback.ToastSuccess})
		} else {
			m.toast(feedback.ToastProps{Title: locales.DaemonStoppedToast(), Type: feedback.ToastInfo})
		}
	}
	if m.post == nil {
		st, err := run()
		finish(st, err)
		return
	}
	post := m.post
	m.background(func() {
		st, err := run()
		post(func() { finish(st, err) })
	})
}
