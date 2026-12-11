package view

import (
	"math"
	"sort"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

// TrayFlyoutHooks connects actions in the macOS menu bar flyout popover back to
// the desktop shell.
type TrayFlyoutHooks struct {
	OpenWindow  func()
	OpenSession func(id string)
	NewSession  func()
	Quit        func()
}

type traySessionKey string

// TraySummary reports how many sessions are actively working and how many
// approval requests are waiting across all live sessions. Safe to call even
// when the main window is closed.
func (m *Model) TraySummary() (working, waiting int) {
	return countTraySummary(m.core.Sessions())
}

func countTraySummary(sessions []agent.Snapshot) (working, waiting int) {
	for _, s := range sessions {
		if s.Status == agent.StatusWorking {
			working++
		}
		waiting += len(s.Approvals)
	}
	return working, waiting
}

// TrayFlyoutView builds the compact native macOS menu bar popover: waiting
// approvals with 1-click Allow/Deny, recent/active sessions, and 3-provider
// live quota meters.
func (m *Model) TrayFlyoutView(c *ui.Context, hooks TrayFlyoutHooks) {
	m.appearanceTheme().Apply(c)
	tk := theme.TokensOf(c)

	waiting, totalWaiting := waitingSessions(m.sessions)
	sessions := trayTopSessions(m.sessions, 6)

	c.Root().Background(ui.Transparent)
	root := ui.Column(c).Fill()
	if !c.Vibrancy() {
		root.Background(tk.BgElevated)
	}
	root.Children(func() {
		// Top header bar.
		ui.Row(c).Height(42).Shrink(0).PaddingX(12).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.AppName()).FontSize(13).FontWeight(600).TextColor(tk.Text).Shrink(0)
			if totalWaiting > 0 {
				display.Tag(c, strconv.Itoa(totalWaiting), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
			}
			ui.Spacer(c)
			if action.ActionIcon(c, lucide.RefreshCw(), small(locales.QuotaRefresh())).Label(locales.QuotaRefresh()).Clicked() {
				m.core.RefreshQuotas()
				m.Refresh()
			}
			if action.ActionIcon(c, lucide.Plus(), small(locales.TrayNewSession())).Label(locales.TrayNewSession()).Clicked() {
				if hooks.NewSession != nil {
					hooks.NewSession()
				}
			}
			if action.Button(c, locales.TrayOpenWindow(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
				if hooks.OpenWindow != nil {
					hooks.OpenWindow()
				}
			}
		})
		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

		// Scrollable body.
		ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Padding(10, 12).Gap(12).Children(func() {
			// 1. Waiting approvals (1-click Allow / Deny right from the menu bar).
			if len(waiting) > 0 {
				ui.Column(c).Gap(6).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, lucide.BellRing()).FontSize(12).TextColor(tk.WarningText).Shrink(0)
						ui.Text(c, locales.TrayWaitingHeader()+" ("+strconv.Itoa(totalWaiting)+")").FontSize(12).FontWeight(600).TextColor(tk.WarningText)
					})
					for _, s := range waiting {
						ui.Column(c.Key(traySessionKey("wait:" + s.ID))).Gap(6).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								providerAvatar(c, tk, s.Provider, avatarStatus(s), 18)
								ui.Text(c, sessionTitle(s)).Grow(1).MinWidth(0).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
							})
							for _, a := range s.Approvals {
								m.approvalCard(c.Key(approvalKey("tray:"+a.ID)), tk, s.ID, a)
							}
						})
					}
				})
				ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
			}

			// 2. Active & recent sessions.
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, locales.TraySessionsHeader()).FontSize(11).FontWeight(600).TextColor(tk.TextDescription)
				if len(sessions) == 0 {
					ui.Text(c, locales.TrayNoSessions()).FontSize(12).TextColor(tk.TextDescription)
				} else {
					for _, s := range sessions {
						m.traySessionRow(c.Key(traySessionKey(s.ID)), tk, s, hooks.OpenSession)
					}
				}
			})

			// 3. Live 3-provider quotas.
			if len(m.quotas) > 0 {
				ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
				ui.Column(c).Gap(6).Children(func() {
					ui.Text(c, locales.TrayQuotasHeader()).FontSize(11).FontWeight(600).TextColor(tk.TextDescription)
					for _, q := range m.quotas {
						m.trayQuotaRow(c.Key(q.Provider), tk, q)
					}
				})
			}
		})

		// Footer bar.
		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
		ui.Row(c).Height(34).Shrink(0).PaddingX(12).Gap(8).AlignItems(ui.Center).Children(func() {
			working, _ := countTraySummary(m.sessions)
			if working > 0 {
				display.Tag(c, locales.StatusWorking()+" · "+strconv.Itoa(working), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
			} else {
				ui.Text(c, locales.StatusIdle()).FontSize(11).TextColor(tk.TextDescription)
			}
			ui.Spacer(c)
			if hooks.Quit != nil {
				if action.Button(c, locales.TrayQuit(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
					hooks.Quit()
				}
			}
		})
	})
}

func (m *Model) traySessionRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, onOpen func(string)) {
	title := sessionTitle(s)
	row := ui.ButtonBase(c).Label(title).Row().Gap(8).Padding(6, 8).Radius(tk.BorderRadius).
		AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillQuaternary)
	}
	row.Children(func() {
		providerAvatar(c, tk, s.Provider, avatarStatus(s), 22)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
			sub := providerName(s.Provider)
			if s.Branch != "" {
				sub += " · " + s.Branch
			}
			ui.Text(c, sub).FontSize(11).TextColor(tk.TextDescription).SingleLine()
		})
		if len(s.Approvals) > 0 {
			display.Tag(c, strconv.Itoa(len(s.Approvals)), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
		} else {
			display.Tag(c, sessionStatus(s), display.TagProps{Size: theme.Small, Color: sessionStatusColor(s)}).Shrink(0)
		}
	})
	if row.Clicked() {
		if onOpen != nil {
			onOpen(s.ID)
		} else {
			m.Select(s.ID)
			m.showSession()
		}
	}
}

func (m *Model) trayQuotaRow(c *ui.Context, tk *theme.Tokens, q quota.Snapshot) {
	ui.Column(c).Gap(3).Children(func() {
		pct, ok := trayMaxQuotaPct(q)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			providerAvatar(c, tk, q.Provider, agent.StatusIdle, 16)
			ui.Text(c, providerName(q.Provider)).FontSize(12).FontWeight(500).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
			if ok {
				ui.Text(c, locales.QuotaUsed(int(math.Round(pct)))).FontSize(11).TextColor(tk.TextSecondary).Shrink(0)
			} else if !q.Configured {
				ui.Text(c, locales.QuotaNotConfigured()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
			} else if q.Failed {
				ui.Text(c, locales.QuotaFailed()).FontSize(11).TextColor(tk.WarningText).Shrink(0)
			} else {
				ui.Text(c, locales.QuotaLoading()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
			}
		})
		if ok {
			feedback.Progress(c, float32(pct), feedback.ProgressProps{
				Size:   theme.Small,
				Status: usageStatus(pct),
			})
		}
	})
}

func trayMaxQuotaPct(q quota.Snapshot) (float64, bool) {
	wins := q.PrimaryWindows()
	if !q.Configured || !q.Available || len(wins) == 0 {
		return 0, false
	}
	best := wins[0].UsedPercent
	for _, w := range wins[1:] {
		if w.UsedPercent > best {
			best = w.UsedPercent
		}
	}
	return best, true
}

func trayTopSessions(sessions []agent.Snapshot, limit int) []agent.Snapshot {
	if len(sessions) == 0 {
		return nil
	}
	out := make([]agent.Snapshot, 0, len(sessions))
	for _, s := range sessions {
		if isWorkflowWorkerSession(s) {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := traySessionPriority(out[i]), traySessionPriority(out[j])
		if pi != pj {
			return pi > pj
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func traySessionPriority(s agent.Snapshot) int {
	switch {
	case len(s.Approvals) > 0:
		return 4
	case s.Status == agent.StatusWorking:
		return 3
	case s.Status == agent.StatusWaiting:
		return 2
	case s.Status == agent.StatusFailed:
		return 1
	default:
		return 0
	}
}
