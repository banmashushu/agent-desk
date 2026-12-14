package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type splitPaneKey string

// ToggleSplit opens or closes the side-by-side split view for comparing two
// sessions in parallel.
func (m *Model) ToggleSplit() {
	if m.splitID != "" {
		m.splitID = ""
		return
	}
	pick := m.defaultSplitTarget()
	if pick == "" {
		m.toast(feedback.ToastProps{Title: locales.SplitNeedTwo(), Type: feedback.ToastInfo})
		return
	}
	m.OpenSplit(pick)
}

// OpenSplit shows session id in the right-hand split pane alongside the
// currently selected session.
func (m *Model) OpenSplit(id string) {
	if id == "" || id == m.selected {
		return
	}
	if _, ok := m.session(id); !ok {
		return
	}
	m.showSession()
	m.splitID = id
}

// SwapSplit swaps the primary and split sessions.
func (m *Model) SwapSplit() {
	if m.splitID == "" || m.splitID == m.selected {
		return
	}
	if _, ok := m.session(m.splitID); !ok {
		m.splitID = ""
		return
	}
	prev := m.selected
	m.Select(m.splitID)
	m.splitID = prev
}

func (m *Model) defaultSplitTarget() string {
	// Prefer a direct child of the active session (great for reviewing delegated work).
	for _, s := range m.sessions {
		if s.ParentID == m.selected && s.ID != m.selected {
			return s.ID
		}
	}
	// Otherwise pick the first other visible session in the sidebar.
	for _, r := range m.shownRows() {
		if r.ID != m.selected {
			return r.ID
		}
	}
	for _, s := range m.sessions {
		if s.ID != m.selected {
			return s.ID
		}
	}
	return ""
}

func (m *Model) splitOptions() []pickOption {
	var out []pickOption
	for _, s := range m.sessions {
		if s.ID == m.selected {
			continue
		}
		out = append(out, pickOption{
			Value:  s.ID,
			Label:  sessionTitle(s),
			Detail: providerName(s.Provider) + " · " + sessionStatus(s),
		})
	}
	return out
}

func (m *Model) splitCard(c *ui.Context, tk *theme.Tokens) {
	if m.splitID == "" {
		return
	}
	if m.splitID == m.selected {
		m.splitID = ""
		return
	}
	s, ok := m.session(m.splitID)
	if !ok {
		m.splitID = ""
		return
	}
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	if m.splitFocusRight {
		if projPath, _ := m.sessionProjectInfo(s); projPath != "" {
			edge = projectAccent(tk, projPath).border
		} else {
			edge = tk.PrimaryBorder
		}
	}
	card := ui.Column(c.Key(splitPaneKey("card"))).Grow(1).Basis(0).MinWidth(0).Margin(0, 8, 8, 0).
		Radius(tk.BorderRadiusLG).Background(tk.BgContainer).Border(1, edge).Clip()
	card.Children(func() {
		m.splitHeader(c, tk, s)
		ui.Box(c).Height(1).Background(tk.BorderSecondary)
		m.transcriptView(c.Key(splitPaneKey("tx")), tk, s)
		m.workingStatusBar(c, tk, s)
		m.approvalCards(c, tk, s)
		m.asyncQuestionCard(c, tk, s)
		m.stepsCard(c, tk, s)
		m.queuedStrip(c, tk, s)
		ui.Box(c.Key(composerKey("split:"+s.ID))).Padding(0, 16, 16, 16).Children(func() {
			m.composerInto(c, tk, s, &m.splitComposerInput, false)
		})
	})
}

func (m *Model) splitHeader(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	ui.Row(c).Height(46).Shrink(0).PaddingX(14).Gap(6).AlignItems(ui.Center).Children(func() {
		if projPath, projName := m.sessionProjectInfo(s); projName != "" {
			m.projectPill(c, tk, projPath, projName, true)
		}
		chosen := s.ID
		if opts := m.splitOptions(); len(opts) > 0 {
			picker(c.Key(splitPaneKey("pick")), &chosen, opts, pickerProps{Small: true}).Label(locales.SplitSelectSession())
			if chosen != s.ID && chosen != "" {
				m.splitID = chosen
			}
		} else {
			ui.Text(c, sessionTitle(s)).FontWeight(600).TextColor(tk.Text).SingleLine()
		}
		display.Tag(c, providerName(s.Provider), display.TagProps{Size: theme.Small}).Shrink(0)
		display.Tag(c, sessionStatus(s), display.TagProps{Size: theme.Small, Color: sessionStatusColor(s)}).Shrink(0)
		ui.Spacer(c)
		if pct, ok := s.Usage.ContextPercent(); ok {
			display.Tag(c, locales.ContextUsage(pct), display.TagProps{Size: theme.Small}).Shrink(0)
		}
		if action.ActionIcon(c, lucide.ArrowLeftRight(), small(locales.SplitSwap())).Label(locales.SplitSwap()).Clicked() {
			m.SwapSplit()
		}
		if action.ActionIcon(c, lucide.X(), small(locales.SplitClose())).Label(locales.SplitClose()).Clicked() {
			m.splitID = ""
		}
	})
}
