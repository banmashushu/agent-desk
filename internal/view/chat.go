package view

import (
	"log/slog"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// contentCard is the middle card: the selected session's header, transcript
// and composer.
func (m *Model) contentCard(c *ui.Context, tk *theme.Tokens) {
	inset := float32(0)
	if !m.sidebarOpen {
		inset = 8
	}
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	card := ui.Column(c).Grow(1).Basis(0).MinWidth(0).Margin(0, 8, 8, inset).
		Radius(tk.BorderRadiusLG).Background(tk.BgContainer).Border(1, edge).Clip()
	m.takeDroppedFiles(card, tk)
	card.Children(func() {
		s, ok := m.Selected()
		if !ok {
			m.emptyContent(c, tk)
			return
		}
		m.sessionHeader(c, tk, s)
		m.findBar(c, tk, s)
		m.transcriptView(c, tk, s)
		m.approvalCards(c, tk, s)
		m.childTasks(c, tk, s)
		m.queuedStrip(c, tk, s)
		m.slashHints(c, tk, s)
		// Keyed, so the composer keeps the focus while the cards and
		// hints above it come and go.
		ui.Box(c.Key(composerKey(s.ID))).Padding(0, 16, 16, 16).Children(func() { m.composer(c, tk, s) })
		m.terminalDrawer(c, tk, s)
	})
}

// emptyContent invites the user to start a session.
func (m *Model) emptyContent(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Margin(ui.Auto).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, locales.ChatEmpty()).TextColor(tk.TextDescription)
		if action.Button(c, locales.NewSessionTitle(), action.ButtonProps{Variant: action.Primary}).Clicked() {
			m.openNewSession()
		}
	})
}

func (m *Model) sessionHeader(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	ui.Row(c).Height(46).Shrink(0).PaddingX(16).Gap(8).AlignItems(ui.Center).Children(func() {
		m.titleEditor(c, tk, s)
		display.Tag(c, providerName(s.Provider), display.TagProps{Size: theme.Small})
		if s.ParentID != "" {
			display.Tag(c, locales.SessionChild(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
		}
		if s.Model != "" {
			display.Tag(c, s.Model, display.TagProps{Size: theme.Small, Variant: display.TagBorderless})
		}
		if s.Branch != "" {
			copyKey := "branch:" + s.ID + ":" + s.Branch
			icon := lucide.GitBranch()
			if m.copied == copyKey {
				icon = lucide.Check()
			}
			btn := ui.ButtonBase(c).Label(locales.CopyBranch(s.Branch)).Row().Gap(4).Padding(0, 6).Height(22).
				Radius(tk.BorderRadiusSM).Background(tk.FillQuaternary).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0)
			btn.Children(func() {
				ui.Icon(c, icon).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
				ui.Text(c, s.Branch).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine()
			})
			if btn.Clicked() {
				c.WriteClipboard(s.Branch)
				m.copied = copyKey
			}
		}
		ui.Spacer(c)
		if text := usageText(s.Usage); text != "" {
			ui.Text(c, text).FontSize(12).TextColor(tk.TextDescription).SingleLine().Shrink(1).MinWidth(0)
		}
		if pct, ok := s.Usage.ContextPercent(); ok {
			var color display.TagColor
			switch {
			case pct >= 90:
				color = display.TagError
			case pct >= 75:
				color = display.TagWarning
			}
			display.Tag(c, locales.ContextUsage(pct), display.TagProps{Size: theme.Small, Color: color}).Shrink(0)
			ui.Text(c, compactCount(s.Usage.ContextUsed)+"/"+compactCount(s.Usage.ContextWindow)).
				Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
		}
		display.Tag(c, statusLabel(s.Status), display.TagProps{Size: theme.Small, Color: statusTagColor(s.Status)})
		if (s.Status == agent.StatusFailed || s.Status == agent.StatusInterrupted) && hasLastUserMessage(s) {
			if action.Button(c, locales.RetryLast(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.retryLastUserMessage(s)
			}
		}
		m.folderActions(c, s)
		if action.ActionIcon(c, lucide.SquareTerminal(), small(locales.TerminalTitle())).Label(locales.TerminalTitle()).Clicked() {
			m.ToggleTerminal()
		}
		if s.ParentID == "" {
			pinIcon, pinLabel := lucide.Pin(), locales.PinSession()
			if s.Pinned {
				pinIcon, pinLabel = lucide.PinOff(), locales.UnpinSession()
			}
			if action.ActionIcon(c, pinIcon, small(pinLabel)).Label(pinLabel).Clicked() {
				m.togglePin(s)
			}
		}
		if len(s.Items) > 0 {
			if action.ActionIcon(c, lucide.Download(), small(locales.ExportMarkdown())).Label(locales.ExportMarkdown()).Clicked() {
				m.exportTranscript(s)
			}
			if action.ActionIcon(c, lucide.GitFork(), small(locales.ForkSession())).Label(locales.ForkSession()).Clicked() {
				m.forkSession(s)
			}
		}
		if m.standsAlone(s) {
			archive := action.ActionIcon(c, lucide.Archive(), small(locales.ArchiveSession())).Disabled(treeBusy(m.sessions, s.ID))
			if archive.Clicked() {
				m.archive(s)
			}
		}
	})
}

func (m *Model) togglePin(s agent.Snapshot) {
	if err := m.core.SetPinned(s.ID, !s.Pinned); err != nil {
		slog.Warn("pinning a session failed", "error", err)
		return
	}
	m.Refresh()
}

func lastUserItem(s agent.Snapshot) (agent.Item, bool) {
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemUser && (s.Items[i].Text != "" || len(s.Items[i].Files) > 0) {
			return s.Items[i], true
		}
	}
	return agent.Item{}, false
}

func hasLastUserMessage(s agent.Snapshot) bool {
	_, ok := lastUserItem(s)
	return ok
}

func (m *Model) retryLastUserMessage(s agent.Snapshot) {
	it, ok := lastUserItem(s)
	if !ok {
		return
	}
	if err := m.core.SendFiles(s.ID, it.Text, it.Files); err != nil {
		slog.Warn("retrying last message failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
		return
	}
	m.Refresh()
}

func (m *Model) forkSession(s agent.Snapshot) {
	id, err := m.core.Fork(s.ID)
	if err != nil {
		slog.Warn("forking a session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ForkFailed(), Type: feedback.ToastError})
		return
	}
	m.Refresh()
	m.Select(id)
	m.showSession()
	m.toast(feedback.ToastProps{Title: locales.Forked(), Type: feedback.ToastSuccess})
}

// transcriptView lists the finished items, then the one being streamed. A
// row is keyed by its item's ID, so the streamed item keeps its row when it
// finishes and its text keeps fading in where it is.
func (m *Model) transcriptView(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	list := m.transcript(s.ID)
	rows := s.Items
	if s.Live != nil {
		rows = append(rows[:len(rows):len(rows)], *s.Live)
	}
	streaming := len(s.Items)
	if s.Live == nil {
		streaming = -1
	}
	list.Key = func(i int) any { return itemKey(rows[i].ID) }
	ui.List(c.Key(sessionKey(s.ID)), list, len(rows), func(i int) {
		m.item(c, tk, s, rows[i], rowKey(s.ID, rows[i].ID), i == streaming)
	}).Grow(1).Basis(0).Padding(16, 24).Gap(16).Justify(ui.End).Children(func() {
		if len(rows) == 0 {
			ui.Text(c, locales.ChatEmptySession()).Margin(ui.Auto).TextColor(tk.TextDescription)
		}
	})
}

// item builds one transcript row. streaming marks the item still being
// written, whose text fades in as it comes.
func (m *Model) item(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, it agent.Item, key string, streaming bool) {
	switch it.Kind {
	case agent.ItemUser:
		ui.Column(c).AlignItems(ui.End).Gap(4).Children(func() {
			if it.Text != "" {
				ui.Text(c, it.Text).Selectable().Padding(8, 12).Radius(14).
					Background(tk.FillTertiary).TextColor(tk.Text).MaxWidth(560)
			}
			if len(it.Files) > 0 {
				m.sentFiles(c, tk, it)
			}
			if it.Text != "" {
				ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
					if action.ActionIcon(c, lucide.Pencil(), small(locales.EditPrompt())).Label(locales.EditPrompt()+" "+it.ID).Clicked() {
						*m.draft(s.ID) = it.Text
						m.focusComposer = true
					}
					if action.ActionIcon(c, lucide.RotateCcw(), small(locales.ResendPrompt())).Label(locales.ResendPrompt()+" "+it.ID).Disabled(s.Status.Busy()).Clicked() {
						if err := m.core.SendFiles(s.ID, it.Text, it.Files); err != nil {
							slog.Warn("resending message failed", "error", err)
							m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
						} else {
							m.Refresh()
						}
					}
				})
			}
		})
	case agent.ItemAgent:
		m.agentReply(c, it, key, streaming)
	case agent.ItemThinking:
		m.thinkingCard(c, tk, it, key, streaming)
	case agent.ItemTool:
		m.toolCard(c, tk, it, key)
	case agent.ItemNote:
		label, text, color := noteWords(it)
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			display.Tag(c, label, display.TagProps{Size: theme.Small, Color: color}).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				if (it.Code == agent.NoteChildResult && it.Title != "") || it.Code == agent.NoteDelegated || it.Code == agent.NoteMerged {
					m.childResultTitle(c, tk, it)
				}
				ui.Text(c, text).TextColor(tk.TextSecondary).Selectable()
			})
		})
	}
}

// noteWords words a note: agent-desk's own notes by their code, in the
// user's language, and other notes by their text.
func noteWords(it agent.Item) (label, text string, color display.TagColor) {
	switch it.Code {
	case agent.NoteAgentError:
		return locales.NoteAgentError(), it.Text, display.TagError
	case agent.NoteDisconnected:
		return locales.NoteLabel(), locales.NoteDisconnected(), display.TagWarning
	case agent.NoteSendFailed:
		return locales.NoteLabel(), locales.NoteSendFailed(), display.TagError
	case agent.NoteNotSent:
		return locales.NoteLabel(), locales.NoteNotSent(), display.TagWarning
	case agent.NoteModelFailed:
		return locales.NoteLabel(), locales.NoteModelFailed(), display.TagWarning
	case agent.NoteTask:
		return locales.NoteTask(), it.Text, display.TagProcessing
	case agent.NoteChildResult:
		return locales.NoteChildResult(), it.Text, display.TagSuccess
	case agent.NoteCancelled:
		return locales.NoteLabel(), locales.NoteCancelled(), display.TagWarning
	case agent.NoteMerged:
		return locales.NoteMerged(), locales.NoteMergedFiles(it.Text), display.TagSuccess
	case agent.NoteDelegated:
		return locales.NoteDelegated(providerName(agent.Provider(it.Title))), it.Text, display.TagProcessing
	case agent.NoteOutOfTime:
		return locales.NoteLabel(), locales.NoteOutOfTime(it.Text), display.TagWarning
	default:
		return locales.NoteLabel(), it.Text, display.TagInfo
	}
}
