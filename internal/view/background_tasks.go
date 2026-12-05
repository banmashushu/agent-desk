package view

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// backgroundListHeight bounds the strip of background tasks; more scroll.
const backgroundListHeight = 220

type backgroundTaskKey string

// backgroundTasks shows, above the composer, the tasks the session's agent
// runs in the background, as agents it set to work, and those that ended
// since the user's last turn: what each does, how far it got, how it ended.
func (m *Model) backgroundTasks(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if len(s.Background) == 0 {
		return
	}
	label := locales.BackgroundTasksTitle() + " · " + strconv.Itoa(len(s.Background))
	if n := s.BackgroundRunning(); n > 0 {
		label = locales.BackgroundTasksTitle() + " · " + locales.ChildTasksRunning(strconv.Itoa(n))
	}
	fold := "bg:" + s.ID // folded apart from the session's children
	open := !m.foldedChildren[fold]
	now := m.now()
	ui.Column(c).Margin(0, 16, 8, 16).Padding(8).Gap(4).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Collapsible(c, label, &open, func() {
			ui.Scroll(c).MaxHeight(backgroundListHeight).Gap(6).Children(func() {
				for _, t := range s.Background {
					m.backgroundTaskRow(c.Key(backgroundTaskKey(t.ID)), tk, s, t, now)
				}
			})
		}).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)
	})
	m.foldedChildren[fold] = !open
}

// backgroundTaskRow is one rich sub-agent / background task card: shows kind
// icon, title, tool/duration progress, optional summary excerpt, status tag,
// and an accent Details pill opening the live sub-agent inspector.
func (m *Model) backgroundTaskRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, t agent.BackgroundTask, now time.Time) {
	title := t.Description
	if title == "" {
		title = t.ID
	}
	btn := ui.ButtonBase(c).Label(locales.TaskInspect()+" "+title).Column().FillWidth().Gap(5).Padding(8, 10).
		Radius(tk.BorderRadius).Background(tk.BgContainer).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Border(1, tk.PrimaryBorder)
	}
	btn.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			icon := lucide.Bot()
			if t.Kind == "shell" {
				icon = lucide.SquareTerminal()
			}
			ui.Box(c).Width(24).Height(24).Radius(12).Background(tk.FillQuaternary).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, icon).FontSize(13).TextColor(tk.Primary).Shrink(0)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(tk.FontSizeSM).FontWeight(600).TextColor(tk.Text).SingleLine()
				if det := taskDetail(t, now); det != "" {
					ui.Text(c, det).FontSize(11).TextColor(tk.TextDescription).SingleLine()
				}
			})
			display.Tag(c, taskStatusLabel(t.Status), display.TagProps{Size: theme.Small, Color: taskStatusColor(t.Status)}).Shrink(0)
			ui.Row(c).Gap(3).Padding(2, 7).Radius(tk.BorderRadiusSM).Background(tk.PrimaryBg).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, locales.ChildCardDetails()).FontSize(11).FontWeight(500).TextColor(tk.PrimaryText).SingleLine()
				ui.Icon(c, lucide.ChevronRight()).FontSize(11).TextColor(tk.PrimaryText).Shrink(0)
			})
		})
		if t.Summary != "" {
			ui.Row(c).FillWidth().Gap(6).Padding(4, 8).Radius(tk.BorderRadiusSM).Background(tk.FillQuaternary).
				AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(2).Height(12).Radius(1).Background(tk.PrimaryBorder).Shrink(0)
				ui.Text(c, firstLine(t.Summary)).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextSecondary).SingleLine()
			})
		}
	})
	if btn.Clicked() {
		m.openBackgroundTask(s, t)
	}
}

// taskDetail says what kind of task t is, what it used last, how much,
// and for how long it ran.
func taskDetail(t agent.BackgroundTask, now time.Time) string {
	var parts []string
	if t.Kind != "" {
		parts = append(parts, t.Kind)
	}
	if t.LastTool != "" && t.Running() {
		parts = append(parts, t.LastTool)
	}
	if t.ToolUses > 0 {
		parts = append(parts, locales.TaskToolUses(strconv.Itoa(t.ToolUses)))
	}
	if !t.Started.IsZero() {
		end := now
		if !t.Stopped.IsZero() {
			end = t.Stopped
		}
		parts = append(parts, humanDuration(end.Sub(t.Started)))
	}
	return strings.Join(parts, " · ")
}

func taskStatusLabel(status string) string {
	switch status {
	case "completed":
		return locales.StatusDone()
	case "failed":
		return locales.StatusFailed()
	case "killed", "stopped", "cancelled":
		return locales.StatusInterrupted()
	}
	if agent.TaskEnded(status) {
		return status
	}
	return locales.StatusWorking()
}

func taskStatusColor(status string) display.TagColor {
	switch {
	case status == "completed":
		return display.TagSuccess
	case status == "failed":
		return display.TagError
	case agent.TaskEnded(status):
		return ""
	}
	return display.TagProcessing
}
