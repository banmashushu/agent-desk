package view

import (
	"errors"
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

type prDialogState struct {
	open      bool
	sessionID string
	title     string
	body      string
	base      string
	draft     bool
	creating  bool
	drafting  bool
	problem   string
	url       string
}

func (m *Model) openPRDialog(s agent.Snapshot) {
	m.prDlg = prDialogState{
		open:      true,
		sessionID: s.ID,
		title:     strings.TrimSpace(s.Title),
	}
}

func (m *Model) submitPR() {
	if m.prDlg.creating {
		return
	}
	title := strings.TrimSpace(m.prDlg.title)
	if title == "" {
		m.prDlg.problem = locales.PrTitleRequired()
		return
	}
	req := gitx.CreatePRRequest{
		Title: title,
		Body:  strings.TrimSpace(m.prDlg.body),
		Base:  strings.TrimSpace(m.prDlg.base),
		Draft: m.prDlg.draft,
	}
	sid := m.prDlg.sessionID
	done := func(url string, err error) {
		m.prDlg.creating = false
		if err != nil {
			slog.Warn("creating pull request failed", "error", err)
			switch {
			case errors.Is(err, gitx.ErrNoGH):
				m.prDlg.problem = locales.PrNoGH()
			case errors.Is(err, gitx.ErrDetachedHEAD):
				m.prDlg.problem = locales.PrDetachedHEAD()
			default:
				m.prDlg.problem = err.Error()
			}
			return
		}
		m.prDlg.url = url
		m.prDlg.problem = ""
		m.toast(feedback.ToastProps{Title: locales.PrCreated(), Description: url, Type: feedback.ToastSuccess})
	}
	if m.post == nil {
		url, err := m.core.CreatePR(sid, req)
		done(url, err)
		return
	}
	m.prDlg.creating = true
	m.prDlg.problem = ""
	core, post := m.core, m.post
	m.background(func() {
		url, err := core.CreatePR(sid, req)
		post(func() { done(url, err) })
	})
}

func (m *Model) askAgentCreatePR() {
	sid := m.prDlg.sessionID
	m.prDlg = prDialogState{}
	if err := m.core.Send(sid, locales.PrAICreatePrompt()); err != nil {
		slog.Warn("sending AI PR prompt failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
		return
	}
	m.Refresh()
}

func (m *Model) autoFillPRFromDiff() {
	if m.prDlg.drafting || m.prDlg.sessionID == "" {
		return
	}
	sid := m.prDlg.sessionID
	apply := func(title, body string, err error) {
		m.prDlg.drafting = false
		if err != nil {
			m.prDlg.problem = locales.PrAutoFillFailed()
			return
		}
		if title != "" {
			m.prDlg.title = title
		}
		if body != "" {
			m.prDlg.body = body
		}
		m.prDlg.problem = ""
	}
	if m.post == nil {
		title, body, err := m.core.AutoDraftPR(sid)
		apply(title, body, err)
		return
	}
	m.prDlg.drafting = true
	core, post := m.core, m.post
	m.background(func() {
		title, body, err := core.AutoDraftPR(sid)
		post(func() { apply(title, body, err) })
	})
}

func (m *Model) prModal(c *ui.Context, tk *theme.Tokens) {
	feedback.Modal(c, &m.prDlg.open, feedback.ModalProps{
		Title:    locales.PrCreateTitle(),
		Width:    520,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			if m.prDlg.url != "" {
				ui.Text(c, locales.PrCreated()).FontWeight(600).TextColor(tk.SuccessText)
				ui.Text(c, m.prDlg.url).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).Selectable()
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					m.copyButton(c, "pr-url:"+m.prDlg.url, m.prDlg.url)
					if action.Button(c, locales.ChangesClose(), action.ButtonProps{Variant: action.Primary}).Clicked() {
						m.prDlg = prDialogState{}
					}
				})
				return
			}
			ui.Column(c).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					formLabel(c, tk, locales.PrTitleLabel())
					ui.Spacer(c)
					if action.Button(c, locales.PrAutoFill(), action.ButtonProps{Size: theme.Small}).
						Disabled(m.prDlg.drafting || m.prDlg.creating).Clicked() {
						m.autoFillPRFromDiff()
					}
				})
				field.Input(c, &m.prDlg.title, field.InputProps{Placeholder: locales.PrTitlePlaceholder()}).Label(locales.PrTitleLabel())
			})
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.PrBaseLabel())
				field.Input(c, &m.prDlg.base, field.InputProps{Placeholder: "main"}).Label(locales.PrBaseLabel())
			})
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.PrBodyLabel())
				field.TextArea(c, &m.prDlg.body, field.TextAreaProps{
					Placeholder: locales.PrBodyPlaceholder(),
					MinRows:     4,
					MaxRows:     8,
				}).Label(locales.PrBodyLabel())
			})
			choice.Checkbox(c, &m.prDlg.draft, locales.PrDraft(), choice.CheckboxProps{})
			if m.prDlg.problem != "" {
				ui.Text(c, m.prDlg.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if action.Button(c, locales.PrAICreate(), action.ButtonProps{}).Disabled(m.prDlg.creating).Clicked() {
					m.askAgentCreatePR()
				}
				ui.Box(c).Grow(1)
				if action.Button(c, locales.NewSessionCancel(), action.ButtonProps{}).Clicked() {
					m.prDlg = prDialogState{}
				}
				if action.Button(c, locales.PrCreateSubmit(), action.ButtonProps{Variant: action.Primary}).Disabled(m.prDlg.creating).Clicked() {
					m.submitPR()
				}
			})
		})
	})
}
