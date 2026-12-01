package view

import (
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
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
	m.composerInto(c, tk, s, &m.composerInput, true)
}

func (m *Model) boundDraft(id string) *string {
	if m.composerBound == nil {
		m.composerBound = map[string]*string{}
	}
	p, ok := m.composerBound[id]
	if !ok {
		cur := *m.draft(id)
		p = &cur
		m.composerBound[id] = p
		if m.composerLast == nil {
			m.composerLast = map[string]string{}
		}
		m.composerLast[id] = cur
	}
	return p
}

func (m *Model) queueDraftReplace(id, next string) {
	*m.draft(id) = next
	if m.pendingDraft == nil {
		m.pendingDraft = map[string]string{}
	}
	m.pendingDraft[id] = next
}

func (m *Model) composerInto(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, handle *ui.Handle, primary bool) {
	id := s.ID
	edge := tk.Fill
	if tk.Dark {
		edge = tk.FillSecondary
	}
	text := m.draft(id)
	bound := m.boundDraft(id)
	ui.Column(c.Key(sessionKey(id))).Radius(16).Border(1, edge).Background(tk.BgElevated).
		Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.03)).Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.04)).
		Children(func() {
			placeholder := locales.ComposerPlaceholder()
			ghostSug := ""
			if primary && *text == "" && *bound == "" {
				ghostSug = m.activeSuggestion(s)
			}
			displayPlaceholder := placeholder
			if ghostSug != "" {
				displayPlaceholder = ghostSug
			}
			m.attachedChips(c, tk, id)
			// Keyed, so the text keeps the focus as files come and go.
			svc := c.Services()
			ui.Box(c.Key(composerKey("text"))).Margin(-1, -1, 0, -1).Children(func() {
				area := field.TextArea(c, bound, field.TextAreaProps{
					Variant:     field.InputBorderless,
					Placeholder: displayPlaceholder,
					MinRows:     2,
					MaxRows:     10,
				}).Bind(handle).Label(placeholder).Padding(0).FontSize(m.chatSize()).LineHeight(1.5).
					OnTextKey(func(k ui.TextKey) bool { return m.onComposerKey(id, k) }).
					OnPaste(func(pasted string) bool { return m.onComposerPaste(id, svc, pasted) })
				if m.composerLast == nil {
					m.composerLast = map[string]string{}
				}
				last := m.composerLast[id]
				if next, ok := m.pendingDraft[id]; ok {
					delete(m.pendingDraft, id)
					area.ReplaceText(0, math.MaxInt, next)
					*bound = next
					*text = next
					m.composerLast[id] = next
				} else if *bound != last {
					*text = *bound
					m.composerLast[id] = *bound
				} else if *text != last {
					area.ReplaceText(0, math.MaxInt, *text)
					*bound = *text
					m.composerLast[id] = *bound
				}
				if primary && m.focusComposer {
					m.focusComposer = false
					handle.Focus(c)
				}
			})
			// The tools and pickers wrap onto more lines when the composer is
			// narrow; workflow, hand-off and send stay at the right, on a line
			// of their own when even that is too narrow.
			ui.Row(c).Padding(4, 8, 8, 8).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).Shrink(1).Basis(160).MinWidth(0).MinHeight(32).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					m.attachButton(c, id)
					if action.ActionIcon(c, lucide.AtSign(), small(locales.ComposerMentionFile())).Label(locales.ComposerMentionFile()).Clicked() {
						m.insertTrigger(id, '@')
						handle.Focus(c)
					}
					if action.ActionIcon(c, lucide.Sparkles(), small(locales.ComposerSkills())).Label(locales.ComposerSkills()).Clicked() {
						m.insertTrigger(id, '$')
						handle.Focus(c)
					}
					m.snippetMenu(c, tk, id, handle)
					m.permissionPicker(c, s)
					m.modelPickers(c, s)
					m.contextMeter(c, tk, s)
				})
				ui.Row(c).Shrink(1).MinWidth(0).MinHeight(32).Margin(0, 0, 0, ui.Auto).Wrap().Justify(ui.End).Gap(6).AlignItems(ui.Center).Children(func() {
					if ghostSug != "" {
						chip := ui.ButtonBase(c).Label(locales.ComposerTabAccept()).Row().Gap(4).Padding(0, 8).Height(24).
							Radius(tk.BorderRadiusSM).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if chip.Hovered() {
							chip.Background(tk.FillTertiary)
						}
						chip.Children(func() {
							ui.Text(c, locales.ComposerTabAccept()).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
						})
						if chip.Clicked() {
							*text = ghostSug
							handle.Focus(c)
						}
					}
					m.workflowMenu(c, tk, s)
					m.delegateMenu(c, tk, s)
					if s.Status.Busy() {
						m.stopButton(c, tk, id)
					}
					m.sendButton(c, tk, id)
				})
			})
		})
}

// onComposerKey handles completion navigation (Up/Down/Tab/Enter/Escape),
// prompt history (Up/Down on an empty/single-line draft), and plain Enter to
// send. It runs outside the build, so it reads the text from k and leaves
// toasts to the next frame.
func (m *Model) onComposerKey(id string, k ui.TextKey) bool {
	if k.Mods != 0 {
		return false
	}
	cur := k.Text()
	*m.draft(id) = cur
	if s, ok := m.session(id); ok {
		if ac, open := m.activeCompletion(s, cur); open && len(ac.items) > 0 {
			switch k.Key {
			case ui.KeyDown:
				m.completeIdx = (m.completeIdx + 1) % len(ac.items)
				return true
			case ui.KeyUp:
				m.completeIdx = (m.completeIdx - 1 + len(ac.items)) % len(ac.items)
				return true
			case ui.KeyEscape:
				m.completeDismissed = true
				return true
			case ui.KeyTab:
				item := ac.items[m.completeIdx]
				next := applyCompletion(cur, ac.start, item.insert)
				m.queueDraftReplace(id, next)
				m.completeIdx = 0
				return true
			case ui.KeyEnter:
				item := ac.items[m.completeIdx]
				if ac.trigger != '/' || !item.exact {
					next := applyCompletion(cur, ac.start, item.insert)
					m.queueDraftReplace(id, next)
					m.completeIdx = 0
					return true
				}
			}
		}
		if (k.Key == ui.KeyUp || k.Key == ui.KeyDown) && !strings.Contains(cur, "\n") {
			if m.stepHistory(s, cur, k) {
				return true
			}
		}
		// Ghost-text follow-up suggestion: Tab / Right accepts into the draft, Esc dismisses.
		if cur == "" {
			if sug := m.activeSuggestion(s); sug != "" {
				switch k.Key {
				case ui.KeyTab, ui.KeyRight:
					m.queueDraftReplace(id, sug)
					return true
				case ui.KeyEscape:
					m.dismissSuggestion(s)
					return true
				}
			}
		}
	}
	if k.Key != ui.KeyEnter {
		return false
	}
	if !m.canSend(id) {
		return true
	}
	delete(m.historyIdx, id)
	delete(m.historySaved, id)
	if err := m.sendFrom(id); err != nil {
		m.sendFailure = sendFailureMessage(err)
		return true
	}
	// Empty once sent; a command short of its argument stays.
	after := *m.draft(id)
	k.SetText(after)
	*m.boundDraft(id) = after
	if m.composerLast == nil {
		m.composerLast = map[string]string{}
	}
	m.composerLast[id] = after
	delete(m.pendingDraft, id)
	return true
}

// stepHistory recalls prior user messages with Up/Down when the composer is
// empty or already browsing history.
func (m *Model) stepHistory(s agent.Snapshot, cur string, k ui.TextKey) bool {
	var hist []string
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemUser && strings.TrimSpace(s.Items[i].Text) != "" {
			hist = append(hist, s.Items[i].Text)
		}
	}
	if len(hist) == 0 {
		return false
	}
	idx := m.historyIdx[s.ID]
	if k.Key == ui.KeyUp {
		if idx == 0 && strings.TrimSpace(cur) != "" {
			return false
		}
		if idx == 0 {
			m.historySaved[s.ID] = cur
		}
		if idx < len(hist) {
			idx++
		}
		m.historyIdx[s.ID] = idx
		next := hist[idx-1]
		m.queueDraftReplace(s.ID, next)
		return true
	}
	// KeyDown
	if idx == 0 {
		return false
	}
	idx--
	m.historyIdx[s.ID] = idx
	next := m.historySaved[s.ID]
	if idx > 0 {
		next = hist[idx-1]
	} else {
		delete(m.historySaved, s.ID)
	}
	m.queueDraftReplace(s.ID, next)
	return true
}

func (m *Model) contextMeter(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	pct, ok := s.Usage.ContextPercent()
	if !ok {
		ui.Text(c, locales.ContextEmpty()).FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
		return
	}
	text := locales.ContextDetail(strconv.Itoa(pct), compactCount(s.Usage.ContextUsed), compactCount(s.Usage.ContextWindow))
	color := tk.TextDescription
	switch {
	case pct >= 90:
		color = tk.ErrorText
	case pct >= 75:
		color = tk.WarningText
	}
	btn := ui.ButtonBase(c).Label(locales.SlashCompact()).Row().Gap(4).Padding(0, 6).Height(22).
		Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Disabled(s.Status.Busy()).Cursor(ui.CursorPointer)
	if btn.Hovered() && !s.Status.Busy() {
		btn.Background(tk.FillQuaternary)
	}
	btn.Children(func() {
		ui.Text(c, text).Font("monospace").FontSize(11).TextColor(color).SingleLine()
	})
	if btn.Clicked() && !s.Status.Busy() {
		m.slashCompact(s, "")
	}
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
