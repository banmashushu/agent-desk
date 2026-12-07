package view

import (
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type queueKey string

// queuedStrip shows user messages queued behind a running turn, with edit
// (put back into composer) and cancel actions.
func (m *Model) queuedStrip(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if len(s.Queued) == 0 {
		return
	}
	ui.Column(c).Margin(0, 16, 8, 16).Padding(8, 10).Gap(4).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Clock()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, locales.QueueTitle(strconv.Itoa(len(s.Queued)))).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary)
		})
		for idx, q := range s.Queued {
			m.queuedRow(c.Key(queueKey(q.ID)), tk, s.ID, idx+1, q)
		}
	})
}

func (m *Model) queuedRow(c *ui.Context, tk *theme.Tokens, sessionID string, index int, q agent.QueuedMessage) {
	summary := firstLine(q.Text)
	if summary == "" && len(q.Files) > 0 {
		names := make([]string, len(q.Files))
		for i, f := range q.Files {
			names[i] = filepath.Base(f)
		}
		summary = strings.Join(names, ", ")
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "#"+strconv.Itoa(index)).Font("monospace").FontSize(10).FontWeight(600).
			Padding(1, 5).Radius(tk.BorderRadiusSM).Background(tk.FillTertiary).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, summary).Grow(1).MinWidth(0).FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine()
		if len(q.Files) > 0 && strings.TrimSpace(q.Text) != "" {
			ui.Row(c).Gap(2).Padding(1, 5).Radius(tk.BorderRadiusSM).Background(tk.FillTertiary).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, lucide.Paperclip()).FontSize(10).TextColor(tk.TextDescription).Shrink(0)
				ui.Text(c, strconv.Itoa(len(q.Files))).Font("monospace").FontSize(10).TextColor(tk.TextDescription).SingleLine()
			})
		}
		if action.ActionIcon(c.Key(menuKey{"queue-send", q.ID}), lucide.ArrowUp(), small(locales.QueueSendNow())).Label(locales.QueueSendNow()).Clicked() {
			if err := m.core.SendQueuedNow(sessionID, q.ID); err != nil {
				slog.Warn("sending a queued message immediately failed", "error", err)
			} else {
				m.Refresh()
			}
		}
		if action.ActionIcon(c.Key(menuKey{"queue-edit", q.ID}), lucide.Pencil(), small(locales.QueueEdit())).Label(locales.QueueEdit()).Clicked() {
			if err := m.core.CancelQueued(sessionID, q.ID); err != nil {
				slog.Warn("canceling a queued message failed", "error", err)
			} else {
				draft := m.draft(sessionID)
				if strings.TrimSpace(*draft) == "" {
					*draft = q.Text
				} else if q.Text != "" {
					*draft = q.Text + "\n" + *draft
				}
				if len(q.Files) > 0 {
					m.attach(sessionID, q.Files)
				}
				m.composerInput.Focus(c)
				m.Refresh()
			}
		}
		if action.ActionIcon(c.Key(menuKey{"queue-cancel", q.ID}), lucide.X(), small(locales.QueueCancel())).Label(locales.QueueCancel()).Clicked() {
			if err := m.core.CancelQueued(sessionID, q.ID); err != nil {
				slog.Warn("canceling a queued message failed", "error", err)
			} else {
				m.Refresh()
			}
		}
	})
}
