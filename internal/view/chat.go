package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/markdown"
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
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Margin(0, 8, 8, inset).
		Radius(tk.BorderRadiusLG).Background(tk.BgContainer).Border(1, edge).Clip().
		Children(func() {
			s, ok := m.Selected()
			if !ok {
				m.emptyContent(c, tk)
				return
			}
			m.sessionHeader(c, tk, s)
			m.transcriptView(c, tk, s)
			m.approvalCards(c, tk, s)
			ui.Box(c).Padding(0, 16, 16, 16).Children(func() { m.composer(c, tk, s) })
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
		ui.Text(c, sessionTitle(s)).FontWeight(600).TextColor(tk.Text).SingleLine()
		display.Tag(c, providerName(s.Provider), display.TagProps{Size: theme.Small})
		if s.ParentID != "" {
			display.Tag(c, locales.SessionChild(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
		}
		if s.Restricted {
			display.Tag(c, locales.SessionRestricted(), display.TagProps{Size: theme.Small, Color: display.TagWarning})
		}
		if s.Model != "" {
			display.Tag(c, s.Model, display.TagProps{Size: theme.Small, Variant: display.TagBorderless})
		}
		ui.Spacer(c)
		display.Tag(c, statusLabel(s.Status), display.TagProps{Size: theme.Small, Color: statusTagColor(s.Status)})
		if m.standsAlone(s) {
			archive := action.ActionIcon(c, lucide.Archive(), small(locales.ArchiveSession())).Disabled(treeBusy(m.sessions, s.ID))
			if archive.Clicked() {
				m.archive(s)
			}
		}
	})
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
		m.item(c, tk, rows[i], i == streaming)
	}).Grow(1).Basis(0).Padding(16, 24).Gap(16).Justify(ui.End).Children(func() {
		if len(rows) == 0 {
			ui.Text(c, locales.ChatEmptySession()).Margin(ui.Auto).TextColor(tk.TextDescription)
		}
	})
}

// item builds one transcript row. streaming marks the item still being
// written, whose text fades in as it comes.
func (m *Model) item(c *ui.Context, tk *theme.Tokens, it agent.Item, streaming bool) {
	switch it.Kind {
	case agent.ItemUser:
		ui.Row(c).Children(func() {
			ui.Spacer(c)
			ui.Text(c, it.Text).Selectable().Padding(8, 12).Radius(14).
				Background(tk.FillTertiary).TextColor(tk.Text).MaxWidth(560)
		})
	case agent.ItemAgent:
		ui.Column(c).MaxWidth(760).Children(func() {
			markdown.Markdown(c, it.Text, markdown.MarkdownProps{Variant: markdown.Chat, Animated: streaming})
		})
	case agent.ItemTool:
		toolCard(c, tk, it)
	case agent.ItemNote:
		label, text, color := noteWords(it)
		ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
			display.Tag(c, label, display.TagProps{Size: theme.Small, Color: color}).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				if it.Code == agent.NoteChildResult && it.Title != "" {
					ui.Text(c, it.Title).FontWeight(600).TextColor(tk.Text).SingleLine()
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
	case agent.NoteOutOfTime:
		return locales.NoteLabel(), locales.NoteOutOfTime(it.Text), display.TagWarning
	default:
		return locales.NoteLabel(), it.Text, display.TagInfo
	}
}

func toolCard(c *ui.Context, tk *theme.Tokens, it agent.Item) {
	ui.Column(c).MaxWidth(760).Padding(8, 12).Gap(6).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			display.Tag(c, locales.ToolLabel(), display.TagProps{Size: theme.Small})
			ui.Text(c, it.Title).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine()
			if it.Failed {
				display.Tag(c, locales.ToolFailed(), display.TagProps{Size: theme.Small, Color: display.TagError})
			}
		})
		if it.Text != "" {
			ui.Text(c, it.Text).Font("monospace").FontSize(tk.FontSizeSM).
				TextColor(tk.TextSecondary).Selectable()
		}
	})
}
