package view

import (
	"log/slog"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

var sendGlyph = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 14 14"><path fill="currentColor" d="M.743 3.773c-.818-.555-.422-1.834.567-1.828l11.496.074a1 1 0 01.837 1.538l-6.189 9.689c-.532.833-1.822.47-1.842-.518L5.525 8.51a1 1 0 01.522-.9l1.263-.686a.808.808 0 00-.772-1.42l-1.263.686a1 1 0 01-1.039-.051L.743 3.773z"/></svg>`))

var stopGlyph = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 12 12"><rect width="12" height="12" rx="2.5" fill="currentColor"/></svg>`))

// composer is the message box of session s: Enter sends, Shift+Enter
// starts a new line. Each session has its own text and undo history. While
// the agent works, a stop button ends its turn; sending then adds to it.
func (m *Model) composer(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	id := s.ID
	edge := tk.Fill
	if tk.Dark {
		edge = tk.FillSecondary
	}
	text := m.draft(id)
	ui.Column(c.Key(sessionKey(id))).Radius(16).Border(1, edge).Background(tk.BgElevated).
		Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.03)).Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.04)).
		Children(func() {
			placeholder := locales.ComposerPlaceholder()
			m.attachedChips(c, tk, id)
			// Keyed, so the text keeps the focus as files come and go.
			ui.Box(c.Key(composerKey("text"))).Margin(-1, -1, 0, -1).Children(func() {
				field.TextArea(c, text, field.TextAreaProps{
					Variant:     field.InputBorderless,
					Placeholder: placeholder,
					MinRows:     2,
					MaxRows:     10,
				}).Label(placeholder).Padding(0).FontSize(14).LineHeight(1.5).
					OnTextKey(func(k ui.TextKey) bool { return m.onComposerKey(id, k) })
			})
			ui.Row(c).Padding(4, 8, 8, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				m.attachButton(c, id)
				m.permissionPicker(c, s)
				m.modelPickers(c, s)
				ui.Spacer(c)
				m.workflowMenu(c, tk, s)
				m.delegateMenu(c, tk, s)
				if s.Status.Busy() {
					m.stopButton(c, tk, id)
				}
				m.sendButton(c, tk, id)
			})
		})
}

// onComposerKey sends on a plain Enter. It runs outside the build, so it
// reads the text from the key and leaves toasts to the next frame.
func (m *Model) onComposerKey(id string, k ui.TextKey) bool {
	if k.Key != ui.KeyEnter || k.Mods != 0 {
		return false
	}
	*m.draft(id) = k.Text()
	if !m.canSend(id) {
		return true
	}
	if err := m.sendFrom(id); err != nil {
		m.sendFailure = sendFailureMessage(err)
		return true
	}
	// Empty once sent; a command short of its argument stays.
	k.SetText(*m.draft(id))
	return true
}

func (m *Model) sendButton(c *ui.Context, tk *theme.Tokens, id string) {
	empty := !m.canSend(id)
	b := ui.ButtonBase(c).Label(locales.ComposerSend()).Size(32, 32).Radius(16).Center().
		Disabled(empty).Cursor(ui.CursorPointer)
	b.Background(tk.Primary).TextColor(tk.BgLayout)
	if empty {
		b.Opacity(0.5).Cursor(ui.CursorNotAllowed)
	}
	b.Children(func() { ui.Icon(c, sendGlyph).FontSize(13) })
	if b.Clicked() && !empty {
		if err := m.sendFrom(id); err != nil {
			m.sendFailure = sendFailureMessage(err)
		}
	}
}

// stopButton ends the running turn: a round button with a filled square, as
// the agents' own clients draw it.
func (m *Model) stopButton(c *ui.Context, tk *theme.Tokens, id string) {
	stop := ui.ButtonBase(c).Label(locales.ComposerStop()).Size(32, 32).Radius(16).Center().
		Border(1, tk.Border).Background(tk.BgContainer).TextColor(tk.Text).Cursor(ui.CursorPointer)
	stop.Children(func() { ui.Icon(c, stopGlyph).FontSize(11) })
	overlay.Tooltip(c, stop, locales.ComposerStop(), overlay.TooltipProps{})
	if !stop.Clicked() {
		return
	}
	if err := m.core.Interrupt(id); err != nil {
		slog.Warn("stopping the agent failed", "error", err)
		feedback.ShowToast(c, feedback.ToastProps{Title: locales.StopFailed(), Type: feedback.ToastError})
	}
}
