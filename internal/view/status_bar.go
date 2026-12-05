package view

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/changes"
	"agent-desk/locales"
)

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
