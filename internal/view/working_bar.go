package view

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// workingPhase classifies what an active session is doing right now so the
// live bottom status strip displays an Antumi-style quiet phase indicator.
func workingPhase(s agent.Snapshot) (phase string, label string, detail string) {
	switch {
	case len(s.Approvals) > 0 || s.Status == agent.StatusWaiting:
		return "asking", locales.WorkingPhaseAsking(), ""
	case s.Live != nil && s.Live.Kind == agent.ItemThinking:
		return "thinking", locales.WorkingPhaseThinking(), cleanThinkingSummary(s.Live.Text)
	case s.Live != nil && s.Live.Kind == agent.ItemTool:
		return "tools", locales.WorkingPhaseTools(), strings.TrimSpace(s.Live.Title)
	case s.Live != nil && s.Live.Kind == agent.ItemAgent:
		return "replying", locales.WorkingPhaseReplying(), ""
	case s.BackgroundRunning() > 0 && !s.Status.Busy():
		return "waiting", locales.WorkingPhaseBackground(), ""
	default:
		return "working", locales.WorkingPhaseProcessing(), ""
	}
}

func formatCompactTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000.0)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000.0)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// workingStatusBar renders a compact Antumi-style live progress row right
// below the transcript while the session is busy: animated phase icon,
// elapsed duration, live output tokens, and active phase/tool summary.
func (m *Model) workingStatusBar(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if s.ID == "" || isDraftSession(s.ID) {
		return
	}
	busy := atWork(s)
	if !busy {
		if m.turnStarted != nil {
			delete(m.turnStarted, s.ID)
		}
		return
	}
	now := m.now()
	if m.turnStarted == nil {
		m.turnStarted = map[string]time.Time{}
	}
	started, ok := m.turnStarted[s.ID]
	if !ok || started.IsZero() {
		started = now
		m.turnStarted[s.ID] = started
	}
	elapsed := now.Sub(started)
	if elapsed < 0 {
		elapsed = 0
	}

	phase, label, detail := workingPhase(s)
	var liveTokens int64
	if s.Live != nil && s.Live.GenTokens > 0 {
		liveTokens = s.Live.GenTokens
	} else if s.Usage.Output > 0 {
		liveTokens = int64(s.Usage.Output)
	}

	ui.Row(c.Key(itemKey("working:"+s.ID))).Shrink(0).Padding(4, 28, 6, 28).Gap(8).
		AlignItems(ui.Center).Children(func() {
		if phase == "asking" {
			ui.Icon(c, lucide.CircleHelp()).FontSize(13).TextColor(tk.WarningText).Shrink(0)
		} else {
			spinningStepIcon(c, lucide.LoaderCircle(), 13, tk.Primary)
		}
		ui.Text(c, formatWorkingElapsed(elapsed)).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
		if liveTokens > 0 {
			ui.Text(c, "·").FontSize(11).TextColor(tk.TextTertiary).Shrink(0)
			ui.Text(c, "↓ "+formatCompactTokens(liveTokens)).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
		}
		ui.Text(c, "·").FontSize(11).TextColor(tk.TextTertiary).Shrink(0)
		lblCol := tk.PrimaryText
		if phase == "asking" {
			lblCol = tk.WarningText
		}
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(lblCol).SingleLine().Shrink(0)
		if detail != "" {
			ui.Text(c, "· "+detail).Grow(1).MinWidth(0).FontSize(11).TextColor(tk.TextDescription).SingleLine()
		}
	})
}

func formatWorkingElapsed(d time.Duration) string {
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
}
