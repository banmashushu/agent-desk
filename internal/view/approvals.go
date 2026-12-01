package view

import (
	"errors"
	"log/slog"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type (
	approvalKey string
	decisionKey string
)

const (
	// approvalTextHeight bounds what an approval asks about, as a long
	// command: it scrolls, and the answers stay in reach below it.
	approvalTextHeight = 200
	// approvalsHeight bounds the approvals waiting together; more scroll.
	approvalsHeight = 420
)

// approvalCards shows what the session waits on, above the composer, so it
// never scrolls out of sight. Only these buttons answer an approval.
func (m *Model) approvalCards(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if len(s.Approvals) == 0 {
		return
	}
	ui.Scroll(c).MaxHeight(approvalsHeight).Shrink(0).Gap(8).Padding(0, 16, 8, 16).Children(func() {
		for _, a := range s.Approvals {
			m.approvalCard(c.Key(approvalKey(a.ID)), tk, s.ID, a)
		}
	})
}

func (m *Model) approvalCard(c *ui.Context, tk *theme.Tokens, sessionID string, a agent.Approval) {
	if a.Kind == agent.ApprovalQuestion && len(a.Questions) > 0 {
		m.questionCard(c, tk, sessionID, a)
		return
	}
	ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadiusLG).
		Border(1, tk.WarningBorder).Background(tk.WarningBg).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			display.Tag(c, approvalKindLabel(a.Kind), display.TagProps{Size: theme.Small, Color: display.TagWarning})
			ui.Text(c, locales.ApprovalWaiting()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			ui.Spacer(c)
			ui.Text(c, locales.ApprovalShortcutHint()).Font("monospace").FontSize(11).TextColor(tk.TextTertiary)
		})
		if a.Title != "" || a.Detail != "" {
			ui.Scroll(c).MaxHeight(approvalTextHeight).Gap(8).Children(func() {
				if a.Title != "" {
					ui.Text(c, a.Title).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).Selectable()
				}
				if a.Detail != "" {
					ui.Text(c, a.Detail).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary).Selectable()
				}
			})
		}
		accessList(c, tk, a.Access)
		if a.Partial {
			ui.Text(c, locales.ApprovalUnreadable()).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
		}
		ui.Row(c).Gap(8).Children(func() {
			for _, d := range a.Options {
				b := action.Button(c.Key(decisionKey(d)), decisionLabel(d), action.ButtonProps{
					Size: theme.Small, Variant: decisionVariant(d),
				})
				if b.Clicked() {
					m.respond(c, sessionID, a.ID, d)
				}
			}
		})
	})
}

// accessList shows what allowing also grants, one line each.
func accessList(c *ui.Context, tk *theme.Tokens, access []agent.Access) {
	if len(access) == 0 {
		return
	}
	ui.Column(c).Gap(2).Children(func() {
		ui.Text(c, locales.ApprovalAlsoGrants()).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.Text)
		for _, x := range access {
			ui.Text(c, "• "+accessLine(x)).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).Selectable()
		}
	})
}

func accessLine(x agent.Access) string {
	switch x.Kind {
	case agent.AccessNetwork:
		return locales.AccessNetwork()
	case agent.AccessRead:
		return locales.AccessRead(x.Path)
	case agent.AccessWrite:
		return locales.AccessWrite(x.Path)
	default:
		return locales.AccessDeny(x.Path)
	}
}

// respond passes the user's click on to the agent. An approval that no
// longer waits was settled already: there is nothing to tell the user.
func (m *Model) respond(c *ui.Context, sessionID, approvalID string, d agent.Decision) {
	err := m.core.Respond(sessionID, approvalID, d)
	if errors.Is(err, agent.ErrNoApproval) {
		m.Refresh()
		return
	}
	if err != nil {
		slog.Warn("answering an approval failed", "error", err)
		feedback.ShowToast(c, feedback.ToastProps{Title: locales.ApprovalFailed(), Type: feedback.ToastError})
		return
	}
	m.Refresh()
}

// ApproveNext approves the first pending approval in the selected session
// (or across all sessions if the selected session has none).
func (m *Model) ApproveNext() { m.decideNextApproval(true) }

// DenyNext denies the first pending approval in the selected session
// (or across all sessions if the selected session has none).
func (m *Model) DenyNext() { m.decideNextApproval(false) }

func (m *Model) nextPendingApproval() (sessionID string, a agent.Approval, ok bool) {
	pick := func(s agent.Snapshot) (agent.Approval, bool) {
		for _, ap := range s.Approvals {
			if ap.Kind != agent.ApprovalQuestion && len(ap.Options) > 0 {
				return ap, true
			}
		}
		return agent.Approval{}, false
	}
	if s, has := m.Selected(); has {
		if ap, found := pick(s); found {
			return s.ID, ap, true
		}
	}
	for _, s := range m.sessions {
		if ap, found := pick(s); found {
			return s.ID, ap, true
		}
	}
	return "", agent.Approval{}, false
}

func (m *Model) decideNextApproval(allow bool) {
	sid, ap, ok := m.nextPendingApproval()
	if !ok {
		return
	}
	var chosen agent.Decision
	if allow {
		for _, d := range ap.Options {
			if d == agent.Allow {
				chosen = d
				break
			}
		}
		if chosen == "" {
			for _, d := range ap.Options {
				if d != agent.Deny && d != agent.DenyAndStop {
					chosen = d
					break
				}
			}
		}
	} else {
		for _, d := range ap.Options {
			if d == agent.Deny {
				chosen = d
				break
			}
		}
		if chosen == "" {
			for _, d := range ap.Options {
				if d == agent.DenyAndStop {
					chosen = d
					break
				}
			}
		}
	}
	if chosen == "" {
		return
	}
	if err := m.core.Respond(sid, ap.ID, chosen); err != nil && !errors.Is(err, agent.ErrNoApproval) {
		slog.Warn("answering approval via shortcut failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ApprovalFailed(), Type: feedback.ToastError})
		return
	}
	m.Refresh()
}

func approvalKindLabel(k agent.ApprovalKind) string {
	switch k {
	case agent.ApprovalCommand:
		return locales.ApprovalCommand()
	case agent.ApprovalFileChange:
		return locales.ApprovalFileChange()
	case agent.ApprovalPermissions:
		return locales.ApprovalPermissions()
	case agent.ApprovalTerminalInput:
		return locales.ApprovalTerminalInput()
	case agent.ApprovalQuestion:
		return locales.ApprovalQuestion()
	default:
		return locales.ApprovalTool()
	}
}

func decisionLabel(d agent.Decision) string {
	switch d {
	case agent.Allow:
		return locales.ApprovalAllow()
	case agent.AllowForSession:
		return locales.ApprovalAllowSession()
	case agent.Deny:
		return locales.ApprovalDeny()
	default:
		return locales.ApprovalDenyStop()
	}
}

func decisionVariant(d agent.Decision) action.ButtonVariant {
	switch d {
	case agent.Allow:
		return action.Primary
	case agent.DenyAndStop:
		return action.Text
	default:
		return action.Default
	}
}
