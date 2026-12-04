package view

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type stepsCardKey string

// stepsCard renders a unified, clean live task/plan checklist above the
// composer for any agent (Claude TodoWrite/Tasks, Codex turn/plan/updated,
// Antigravity ACP plan/update_steps).
func (m *Model) stepsCard(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if len(s.Steps) == 0 {
		return
	}
	done := 0
	activeTitle := ""
	for _, st := range s.Steps {
		if st.Status == agent.StepDone {
			done++
		}
		if st.Status == agent.StepInProgress && activeTitle == "" {
			activeTitle = st.Title
		}
	}
	folded := m.foldedSteps[s.ID]
	running := s.Status == agent.StatusWorking

	ui.Column(c.Key(stepsCardKey(s.ID))).Shrink(0).Margin(0, 20, 6, 20).Padding(8, 12).Gap(6).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgContainerSecondary).Children(func() {
		// Collapsible summary row.
		hdr := ui.ButtonBase(c).Label(locales.StepsToggle()).Row().Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		hdr.Children(func() {
			hdrIcon := lucide.ListChecks()
			hdrColor := tk.TextSecondary
			spinning := false
			if done == len(s.Steps) {
				hdrIcon = lucide.CircleCheck()
				hdrColor = tk.SuccessText
			} else if running && activeTitle != "" {
				hdrIcon = lucide.LoaderCircle()
				hdrColor = tk.Primary
				spinning = true
			}
			if spinning {
				spinningStepIcon(c, hdrIcon, 13, hdrColor)
			} else {
				ui.Icon(c, hdrIcon).FontSize(13).TextColor(hdrColor).Shrink(0)
			}
			ui.Text(c, locales.StepsProgress(strconv.Itoa(done), strconv.Itoa(len(s.Steps)))).
				FontSize(12).FontWeight(500).TextColor(tk.TextSecondary).SingleLine().Shrink(0)
			if folded && activeTitle != "" {
				ui.Text(c, "· "+activeTitle).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text).SingleLine()
			} else {
				ui.Spacer(c)
			}
			chev := lucide.ChevronUp()
			if folded {
				chev = lucide.ChevronDown()
			}
			ui.Icon(c, chev).FontSize(13).TextColor(tk.TextDescription).Shrink(0)
		})
		if hdr.Clicked() {
			if m.foldedSteps == nil {
				m.foldedSteps = map[string]bool{}
			}
			m.foldedSteps[s.ID] = !folded
		}
		if folded {
			return
		}

		renderRows := func() {
			for i, st := range s.Steps {
				stepRow(c.Key(i), tk, st, running)
			}
		}
		if len(s.Steps) > 6 {
			ui.Scroll(c).MaxHeight(180).Gap(6).Children(renderRows)
		} else {
			ui.Column(c).Gap(6).Children(renderRows)
		}
	})
}

func stepRow(c *ui.Context, tk *theme.Tokens, st agent.Step, running bool) {
	icon := lucide.CircleDashed()
	iconColor := tk.TextDescription
	textColor := tk.TextSecondary
	weight := 400
	spin := false
	switch st.Status {
	case agent.StepDone:
		icon = lucide.CircleCheck()
		iconColor = tk.TextDescription
		textColor = tk.TextDescription
	case agent.StepInProgress:
		if running {
			icon = lucide.LoaderCircle()
			iconColor = tk.Primary
			textColor = tk.Text
			weight = 500
			spin = true
		} else {
			icon = lucide.CircleDot()
			iconColor = tk.TextSecondary
			textColor = tk.TextSecondary
		}
	case agent.StepFailed:
		icon = lucide.CircleX()
		iconColor = tk.ErrorText
		textColor = tk.ErrorText
	case agent.StepSkipped:
		icon = lucide.CircleMinus()
		iconColor = tk.TextDescription
		textColor = tk.TextDescription
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if spin {
			spinningStepIcon(c, icon, 14, iconColor)
		} else {
			ui.Icon(c, icon).FontSize(14).TextColor(iconColor).Shrink(0)
		}
		text := ui.Text(c, st.Title).Grow(1).MinWidth(0).FontSize(13).TextColor(textColor)
		if weight != 400 {
			text.FontWeight(weight)
		}
	})
}

func spinningStepIcon(c *ui.Context, svg *ui.SVG, size float32, col ui.Color) {
	ui.Box(c).Size(size, size).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		secs := float32(p.Now().UnixMilli()%1200) / 1200.0
		degrees := secs * 360.0
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		p.Transform(ui.Rotation(degrees), cx, cy, func() {
			p.Icon(svg, r, col)
		})
		p.AnimationFrame()
	})
}
