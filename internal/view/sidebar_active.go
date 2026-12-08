package view

import (
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type activeStripKey string

// sidebarActiveSessions returns sessions that belong in the pinned "Running"
// strip at the top of the sidebar: waiting approvals first, then actively
// working agents, then recently settled unread sessions (so finished agents
// don't vanish before the user checks them).
func (m *Model) sidebarActiveSessions() []agent.Snapshot {
	var out []agent.Snapshot
	for _, s := range m.sessions {
		if isWorkflowWorkerSession(s) {
			continue
		}
		if len(s.Approvals) > 0 || s.AtWork() || m.unread(s) {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b agent.Snapshot) int {
		pa, pb := activePriority(a), activePriority(b)
		if pa != pb {
			return pa - pb
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	return out
}

func activePriority(s agent.Snapshot) int {
	switch {
	case len(s.Approvals) > 0 || s.Status == agent.StatusWaiting:
		return 0
	case s.Status == agent.StatusWorking || inBackground(s):
		return 1
	default:
		return 2
	}
}

func (m *Model) sidebarFilterCounts() (attention, running int) {
	for _, s := range m.sessions {
		if isWorkflowWorkerSession(s) {
			continue
		}
		if m.needsUser(s) {
			attention++
		}
		if s.AtWork() {
			running++
		}
	}
	return attention, running
}

// sidebarActiveSection pins currently running, approval-waiting, and unread
// finished agents above the scrollable project tree. It hides completely when
// empty, while searching, or when the Running filter tab is already selected.
func (m *Model) sidebarActiveSection(c *ui.Context, tk *theme.Tokens) {
	if m.sidebarFilter == filterRunning || strings.TrimSpace(m.sidebarQuery) != "" {
		return
	}
	active := m.sidebarActiveSessions()
	if len(active) == 0 {
		return
	}

	hasWaiting := false
	hasWorking := false
	for _, s := range active {
		if len(s.Approvals) > 0 || s.Status == agent.StatusWaiting {
			hasWaiting = true
		}
		if s.Status == agent.StatusWorking {
			hasWorking = true
		}
	}

	ui.Column(c.Key(activeStripKey("card"))).Shrink(0).Margin(0, 8, 6, 8).Padding(5, 6).Gap(2).
		Radius(tk.BorderRadius).Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
		// Compact collapsible header.
		hdr := ui.ButtonBase(c.Key(activeStripKey("hdr"))).Label(locales.SidebarActiveAgents(strconv.Itoa(len(active)))).
			Row().Height(22).Padding(0, 4).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		hdr.Children(func() {
			switch {
			case hasWaiting:
				ui.Box(c).Size(7, 7).Radius(3.5).Background(tk.WarningText).Shrink(0)
			case hasWorking:
				spinningStepIcon(c, lucide.LoaderCircle(), 11, tk.Primary)
			default:
				ui.Box(c).Size(7, 7).Radius(3.5).Background(tk.Primary).Shrink(0)
			}
			ui.Text(c, locales.SidebarActiveAgents(strconv.Itoa(len(active)))).
				FontSize(11).FontWeight(600).TextColor(tk.TextSecondary).SingleLine().Grow(1).MinWidth(0)
			chev := lucide.ChevronUp()
			if m.foldedActive {
				chev = lucide.ChevronDown()
			}
			ui.Icon(c, chev).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
		})
		if hdr.Clicked() {
			m.foldedActive = !m.foldedActive
		}
		if m.foldedActive {
			return
		}

		renderRows := func() {
			for _, s := range active {
				m.sidebarActiveRow(c, tk, s)
			}
		}
		if len(active) > 4 {
			ui.Scroll(c).MaxHeight(128).Gap(2).Children(renderRows)
		} else {
			ui.Column(c).Gap(2).Children(renderRows)
		}
	})
}

func (m *Model) sidebarActiveRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	selected := s.ID == m.selected && !m.pageOpen()
	title := sessionTitle(s)
	proj := ""
	if p := projectOf(s); p != "" {
		proj = filepath.Base(p)
	}
	outer := ui.Row(c.Key(activeStripKey("row:"+s.ID))).Height(30).Padding(0, 4, 0, 5).Gap(4).
		AlignItems(ui.Center).Radius(tk.BorderRadiusSM)
	if selected {
		outer.Background(tk.FillSecondary)
	} else if outer.Hovered() {
		outer.Background(tk.FillTertiary)
	}
	outer.Children(func() {
		btn := ui.ButtonBase(c).Label("active " + title).Row().Grow(1).MinWidth(0).Height(30).Gap(6).
			AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer)
		btn.Children(func() {
			bg, fg := providerColors(tk, s.Provider)
			ui.Box(c).Size(18, 18).Shrink(0).Radius(5).Background(bg).Center().Children(func() {
				ui.Icon(c, providerGlyph(s.Provider)).FontSize(11).TextColor(fg)
			})
			txt := ui.Text(c, title).FontSize(12).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(24)
			if selected || m.unread(s) {
				txt.FontWeight(500)
			}
			if proj != "" {
				ui.Text(c, proj).FontSize(10).TextColor(tk.TextQuaternary).SingleLine().Shrink(1).MaxWidth(64)
			}
		})
		if btn.Clicked() {
			if m.splitID == s.ID {
				m.splitID = m.selected
			}
			m.Select(s.ID)
			m.showSession()
		}

		if outer.Hovered() && s.AtWork() {
			if action.ActionIcon(c, lucide.Square(), small(locales.ComposerStop())).Label(locales.ComposerStop() + " " + s.ID).Clicked() {
				if err := m.core.Interrupt(s.ID); err != nil {
					slog.Warn("stopping active agent failed", "session", s.ID, "error", err)
					m.toast(feedback.ToastProps{Title: locales.SlashStopFailed(), Type: feedback.ToastError})
				}
			}
		} else if len(s.Approvals) > 0 {
			waitingTag(c, s)
		} else if s.Status == agent.StatusWorking || inBackground(s) {
			spinningStepIcon(c, lucide.LoaderCircle(), 11, tk.Primary)
		} else if m.unread(s) {
			dotColor := tk.Primary
			if s.Status == agent.StatusFailed {
				dotColor = tk.ErrorText
			}
			ui.Box(c).Size(6, 6).Radius(3).Background(dotColor).Shrink(0)
		}
	})
}
