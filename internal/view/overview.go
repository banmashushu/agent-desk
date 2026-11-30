package view

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

const overviewWidth = 880

// tree is a session the user started with every session under it, in
// the sidebar's order.
type tree struct {
	rows []sessionRow
}

func (t tree) root() agent.Snapshot { return t.rows[0].Snapshot }

// active reports whether a session of the tree works or waits.
func (t tree) active() bool {
	for _, r := range t.rows {
		if r.Status.Busy() {
			return true
		}
	}
	return false
}

// trees groups the sessions into trees, keeping those whose root started
// an agent, and with activeOnly those at work.
func trees(sessions []agent.Snapshot, activeOnly bool) []tree {
	var out []tree
	for _, r := range treeRows(sessions) {
		if r.depth == 0 {
			out = append(out, tree{})
		}
		if len(out) > 0 {
			out[len(out)-1].rows = append(out[len(out)-1].rows, r)
		}
	}
	kept := out[:0:0]
	for _, t := range out {
		if len(t.rows) > 1 && (!activeOnly || t.active()) {
			kept = append(kept, t)
		}
	}
	return kept
}

// OpenOverview shows every tree of agents at once.
func (m *Model) OpenOverview() {
	m.overviewOpen, m.settingsOpen, m.inboxOpen = true, false, false
}

// overviewPage shows the trees of agents: what each agent does, what waits
// for the user, and a click from each agent's transcript.
func (m *Model) overviewPage(c *ui.Context, tk *theme.Tokens) {
	if c.Shortcut(0, ui.KeyEscape) && !m.newSession.open && !m.inboxOpen {
		m.overviewOpen = false
	}
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Margin(0, 8, 8, 0).
		Radius(tk.BorderRadiusLG).Background(tk.BgContainer).Border(1, edge).Clip().
		Children(func() {
			m.overviewHeader(c, tk)
			ui.Scroll(c).Grow(1).Basis(0).Padding(8, 24, 32, 24).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(overviewWidth).MaxWidthPercent(100).Gap(12).Children(func() {
					m.overviewStats(c, tk)
					list := trees(m.sessions, !m.overviewAll)
					if len(list) == 0 {
						empty := locales.OverviewEmpty()
						if m.overviewAll {
							empty = locales.OverviewEmptyAll()
						}
						ui.Text(c, empty).Margin(48, 0, 0, 0).TextColor(tk.TextDescription)
					}
					for _, t := range list {
						m.treeCard(c.Key(sessionKey(t.root().ID)), tk, t)
					}
				})
			})
		})
}

func (m *Model) overviewStats(c *ui.Context, tk *theme.Tokens) {
	var totalUsage agent.Usage
	var totalCost float64
	var running, waiting int
	for _, s := range m.sessions {
		totalUsage = totalUsage.Plus(s.Usage)
		totalCost += agent.EstimateCostUSD(s.Provider, s.Model, s.Usage)
		switch s.Status {
		case agent.StatusWorking:
			running++
		case agent.StatusWaiting:
			waiting++
		}
	}
	tokenVal := compactCount(totalUsage.Tokens())
	tokenSub := locales.OverviewTokenDetail(compactCount(totalUsage.Input), compactCount(totalUsage.Output))
	if hit, ok := agent.CacheHitPercent(totalUsage); ok {
		tokenSub += " · " + locales.OverviewCacheHit(strconv.Itoa(hit))
	}
	ui.Row(c).Gap(10).Children(func() {
		statCard(c, tk, locales.OverviewStatSessions(), strconv.Itoa(len(m.sessions)), locales.OverviewStatActive(strconv.Itoa(running), strconv.Itoa(waiting)))
		statCard(c, tk, locales.OverviewStatTokens(), tokenVal, tokenSub)
		statCard(c, tk, locales.OverviewStatCost(), agent.FormatCostUSD(totalCost), locales.OverviewStatCostNote())
	})
}

func statCard(c *ui.Context, tk *theme.Tokens, label, value, sub string) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Padding(12, 14).Gap(4).
		Radius(tk.BorderRadiusLG).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(tk.TextDescription).SingleLine()
		ui.Text(c, value).FontSize(20).FontWeight(600).TextColor(tk.Text).SingleLine()
		if sub != "" {
			ui.Text(c, sub).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
		}
	})
}

func (m *Model) overviewHeader(c *ui.Context, tk *theme.Tokens) {
	running, waiting, done := 0, 0, 0
	for _, s := range m.sessions {
		switch {
		case len(s.Approvals) > 0:
			waiting++
		case s.Status.Busy():
			running++
		case s.ParentID != "" && s.Status == agent.StatusDone:
			done++
		}
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(12, 16, 12, 12).Children(func() {
		if action.ActionIcon(c, lucide.ArrowLeft(), small(locales.SettingsBack())).Clicked() {
			m.overviewOpen = false
		}
		ui.Text(c, locales.OverviewTitle()).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text)
		display.Tag(c, locales.OverviewRunning(strconv.Itoa(running)), display.TagProps{Color: display.TagProcessing})
		display.Tag(c, locales.OverviewWaiting(strconv.Itoa(waiting)), display.TagProps{Color: display.TagWarning})
		display.Tag(c, locales.OverviewDone(strconv.Itoa(done)), display.TagProps{Color: display.TagSuccess})
		ui.Spacer(c)
		activeOnly := !m.overviewAll
		choice.Checkbox(c, &activeOnly, locales.OverviewActiveOnly(), choice.CheckboxProps{})
		m.overviewAll = !activeOnly
	})
}

// treeCard is one tree: its root, then each agent under it, indented.
func (m *Model) treeCard(c *ui.Context, tk *theme.Tokens, t tree) {
	ui.Column(c).Gap(2).Padding(8).Radius(tk.BorderRadiusLG).Border(1, tk.BorderSecondary).Children(func() {
		if text := usageText(treeUsage(t)); text != "" {
			ui.Text(c, locales.TreeUsage(text)).Padding(0, 8, 4, 8).FontSize(12).TextColor(tk.TextDescription)
		}
		for _, r := range t.rows {
			m.overviewRow(c.Key(sessionKey(r.ID)), tk, r)
		}
	})
}

func (m *Model) overviewRow(c *ui.Context, tk *theme.Tokens, r sessionRow) {
	s := r.Snapshot
	ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(0, 0, 0, float32(r.depth)*24).Children(func() {
		open := ui.ButtonBase(c).Label(locales.ChildOpen()+" "+sessionTitle(s)).Row().Grow(1).MinWidth(0).
			Padding(6, 8).Gap(10).AlignItems(ui.Center).Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
		if open.Hovered() {
			open.Background(tk.FillTertiary)
		}
		open.Children(func() {
			display.AgentAvatar(c, display.AgentAvatarProps{Seed: s.ID, Name: providerName(s.Provider), Size: 26, State: avatarState(s.Status)})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				weight := 500
				if r.depth == 0 {
					weight = 600
				}
				ui.Text(c, sessionTitle(s)).FontWeight(weight).TextColor(tk.Text).SingleLine()
				detail := providerName(s.Provider) + " · " + permissionName(agent.FitPermission(s.Provider, s.Permission)) + " · " + activity(s)
				ui.Text(c, detail).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
			})
			if s.Branch != "" {
				display.Tag(c, s.Branch, display.TagProps{Size: theme.Small, Variant: display.TagBorderless, Icon: lucide.GitBranch()})
			}
			if n := len(s.Approvals); n > 0 {
				display.Tag(c, locales.ChildWaiting(strconv.Itoa(n)), display.TagProps{Size: theme.Small, Color: display.TagWarning})
			}
			display.Tag(c, statusLabel(s.Status), display.TagProps{Size: theme.Small, Color: statusTagColor(s.Status)})
		})
		if open.Clicked() {
			m.OpenSession(s.ID)
		}
		if s.Status.Busy() {
			stop := action.ActionIcon(c, lucide.Square(), small(locales.ComposerStop())).Label(locales.ComposerStop() + " " + sessionTitle(s))
			if stop.Clicked() {
				m.stopChild(c, s)
			}
		}
	})
}
