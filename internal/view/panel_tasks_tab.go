package view

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type panelTaskKey string

// sessionTaskCount counts active/recorded delegation items for s (child
// sessions + native background sub-agents + live checklist steps).
func (m *Model) sessionTaskCount(s agent.Snapshot) int {
	if s.ID == "" {
		return 0
	}
	return len(children(m.sessions, s.ID)) + len(s.Background) + len(s.Steps)
}

// panelTasksSection shows a unified right-panel inspector of the current
// session's checklist steps, delegated child sessions, and native background
// sub-agents so users can monitor everything in one calm place.
func (m *Model) panelTasksSection(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	kids := children(m.sessions, s.ID)
	hasSteps := len(s.Steps) > 0
	hasKids := len(kids) > 0
	hasBg := len(s.Background) > 0
	if !hasSteps && !hasKids && !hasBg {
		panelSection(c, tk, locales.PanelTabTasks(), locales.PanelTasksEmpty())
		return
	}

	now := m.now()
	running := s.Status == agent.StatusWorking

	ui.Column(c).Padding(10).Gap(12).Children(func() {
		if hasSteps {
			done := 0
			for _, st := range s.Steps {
				if st.Status == agent.StepDone {
					done++
				}
			}
			ui.Column(c.Key(panelTaskKey("steps"))).Gap(6).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.PanelTasksChecklist()).Grow(1).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
					ui.Text(c, strconv.Itoa(done)+"/"+strconv.Itoa(len(s.Steps))).FontSize(11).TextColor(tk.TextTertiary)
				})
				ui.Column(c).Padding(8, 10).Gap(6).Radius(tk.BorderRadius).
					Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
					for i, st := range s.Steps {
						stepRow(c.Key(panelTaskKey("st:"+strconv.Itoa(i))), tk, st, running)
					}
				})
			})
		}

		if hasKids {
			ui.Column(c.Key(panelTaskKey("children"))).Gap(6).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.PanelTasksSubAgents()).Grow(1).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
					ui.Text(c, strconv.Itoa(len(kids))).FontSize(11).TextColor(tk.TextTertiary)
				})
				for _, k := range kids {
					m.childRow(c.Key(panelTaskKey("kid:"+k.ID)), tk, k)
				}
			})
		}

		if hasBg {
			ui.Column(c.Key(panelTaskKey("bg"))).Gap(6).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.BackgroundTasksTitle()).Grow(1).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
					ui.Text(c, strconv.Itoa(len(s.Background))).FontSize(11).TextColor(tk.TextTertiary)
				})
				for _, t := range s.Background {
					m.backgroundTaskRow(c.Key(panelTaskKey("bg:"+t.ID)), tk, s, t, now)
				}
			})
		}
	})
}
