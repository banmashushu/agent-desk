package view

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

type activeStripKey string

// sidebarActiveSessions returns sessions that belong in the pinned "Running"
// strip at the top of the sidebar: waiting approvals first, then actively
// working agents, then recently settled unread sessions (so finished agents
// don't vanish before the user checks them).
func (m *Model) sidebarActiveSessions() []agent.Snapshot {
	var out []agent.Snapshot
	for _, s := range m.visibleSidebarSessions() {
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
	for _, s := range m.visibleSidebarSessions() {
		if m.sidebarProject != "" && projectOf(s) != m.sidebarProject {
			continue
		}
		if m.needsUser(s) {
			attention++
		}
		if s.AtWork() {
			running++
		}
	}
	attention += len(m.attentionWorkflowRuns())
	return attention, running
}

func (m *Model) sidebarRecentCount() int {
	now := m.now()
	compID := m.companionSessionID()
	n := 0
	for _, s := range m.visibleSidebarSessions() {
		if s.ParentID != "" {
			continue
		}
		if m.sidebarProject != "" && projectOf(s) != m.sidebarProject {
			continue
		}
		if compID != "" && s.ID == compID {
			continue
		}
		if sessionFreshness(s, now) == freshJustRan {
			n++
		}
	}
	return n
}

func (m *Model) sidebarActiveWorkflowRuns() []wfengine.RunRecord {
	var out []wfengine.RunRecord
	for _, r := range m.wfCanvas.runs {
		if !r.Status.Terminal() || len(m.workflowRunApprovals(r)) > 0 {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b wfengine.RunRecord) int {
		wa := a.Status == wfengine.RunWaitingGate || len(m.workflowRunApprovals(a)) > 0
		wb := b.Status == wfengine.RunWaitingGate || len(m.workflowRunApprovals(b)) > 0
		if wa != wb {
			if wa {
				return -1
			}
			return 1
		}
		return b.StartedAt.Compare(a.StartedAt)
	})
	return out
}

// sidebarActiveSection pins currently running, approval-waiting, and unread
// finished agents (plus active workflow runs) above the scrollable project tree.
// It hides completely when empty, while searching, or when the Running filter tab is already selected.
func (m *Model) sidebarActiveSection(c *ui.Context, tk *theme.Tokens) {
	if m.sidebarFilter == filterRunning || m.sidebarFilter == filterRecent || m.sidebarFilter == filterAttention || strings.TrimSpace(m.sidebarQuery) != "" {
		return
	}
	active := m.sidebarActiveSessions()
	activeRuns := m.sidebarActiveWorkflowRuns()
	total := len(active) + len(activeRuns)
	if total == 0 {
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
	for _, r := range activeRuns {
		if r.Status == wfengine.RunWaitingGate || len(m.workflowRunApprovals(r)) > 0 {
			hasWaiting = true
		}
		if r.Status == wfengine.RunRunning || r.Status == wfengine.RunPending {
			hasWorking = true
		}
	}

	ui.Column(c.Key(activeStripKey("card"))).Shrink(0).Margin(0, 8, 6, 8).Padding(5, 6).Gap(2).
		Radius(tk.BorderRadius).Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
		// Compact collapsible header.
		hdr := ui.ButtonBase(c.Key(activeStripKey("hdr"))).Label(locales.SidebarActiveAgents(strconv.Itoa(total))).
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
			ui.Text(c, locales.SidebarActiveAgents(strconv.Itoa(total))).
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
			for _, r := range activeRuns {
				m.sidebarActiveWorkflowRow(c, tk, r)
			}
			for _, s := range active {
				m.sidebarActiveRow(c, tk, s)
			}
		}
		if total > 4 {
			ui.Scroll(c).MaxHeight(148).Gap(2).Children(renderRows)
		} else {
			ui.Column(c).Gap(2).Children(renderRows)
		}
	})
}

func (m *Model) sidebarActiveWorkflowRow(c *ui.Context, tk *theme.Tokens, r wfengine.RunRecord) {
	selected := m.wfCanvas.open && m.wfCanvas.tab == wfTabRuns && m.wfCanvas.selectedRunID == r.ID
	done, total, _ := workflowRunProgress(r)
	approvals := m.workflowRunApprovals(r)
	waiting := r.Status == wfengine.RunWaitingGate || len(approvals) > 0
	title := r.DisplayTitle()

	outer := ui.Column(c.Key(activeStripKey("wf:"+r.ID))).Padding(3, 5, 4, 5).Gap(3).Radius(tk.BorderRadiusSM)
	if selected {
		outer.Background(tk.FillSecondary)
	} else if outer.Hovered() {
		outer.Background(tk.FillTertiary)
	}
	outer.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			btn := ui.ButtonBase(c).Label("workflow " + title).Row().Grow(1).MinWidth(0).Height(22).Gap(6).
				AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer)
			btn.Children(func() {
				ui.Box(c).Size(18, 18).Shrink(0).Radius(5).Background(tk.PrimaryBg).Center().Children(func() {
					ui.Icon(c, lucide.Workflow()).FontSize(11).TextColor(tk.Primary)
				})
				txt := ui.Text(c, title).FontSize(12).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(24)
				if selected || waiting {
					txt.FontWeight(500)
				}
				ui.Text(c, fmt.Sprintf("%d/%d", done, total)).Font("monospace").FontSize(10).TextColor(tk.TextDescription).SingleLine().Shrink(0)
			})
			if btn.Clicked() {
				m.OpenWorkflowRun(r.ID)
			}
			if outer.Hovered() && !r.Status.Terminal() {
				if action.ActionIcon(c, lucide.Square(), small(locales.WfCanvasStop())).Label(locales.WfCanvasStop() + " wf:" + r.ID).Clicked() {
					m.stopWorkflowRun(r.ID)
				}
			} else if waiting {
				display.Tag(c, locales.StatusWaiting(), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
			} else {
				spinningStepIcon(c, lucide.LoaderCircle(), 11, tk.Primary)
			}
		})
		wfProgressBar(c, tk, done, total, 2, wfRunBarColor(tk, r.Status, len(approvals) > 0))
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
