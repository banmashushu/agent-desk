package view

import (
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type revertReq struct {
	sessionID string
	path      string
}

func (m *Model) requestRevert(sessionID, path string) {
	m.revertTarget = revertReq{sessionID: sessionID, path: path}
}

func (m *Model) revertConfirmDialog(c *ui.Context, tk *theme.Tokens) {
	open := m.revertTarget.path != ""
	req := linger(m, "revert", m.revertTarget, open)
	yes := feedback.Modal(c, &open, feedback.ModalProps{
		Title:      locales.ChangesRevertTitle(),
		OkText:     locales.ChangesRevertConfirm(),
		CancelText: locales.QuitCancel(),
	}, func() {
		ui.Text(c, locales.ChangesRevertBody(req.path)).TextColor(tk.TextSecondary)
	})
	if !open || yes {
		m.revertTarget = revertReq{}
	}
	if yes && req.path != "" {
		m.doRevertFile(req)
	}
}

func (m *Model) doRevertFile(req revertReq) {
	done := func(err error) {
		if err != nil {
			slog.Warn("reverting a changed file failed", "path", req.path, "error", err)
			m.toast(feedback.ToastProps{Title: locales.ChangesRevertFailed(), Description: req.path, Type: feedback.ToastError})
			return
		}
		m.toast(feedback.ToastProps{Title: locales.ChangesReverted(req.path), Type: feedback.ToastSuccess})
		if s, ok := m.session(req.sessionID); ok {
			m.core.RefreshChanges(s)
		}
	}
	if m.post == nil {
		done(m.core.RevertFile(req.sessionID, req.path))
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		err := core.RevertFile(req.sessionID, req.path)
		post(func() { done(err) })
	})
}

func (m *Model) commitBar(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(4, 0, 0, 0).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			field.Input(c, &m.commitMsg, field.InputProps{
				Placeholder: locales.ChangesCommitPlaceholder(),
				Size:        theme.Small,
				Variant:     field.InputFilled,
			}).Label(locales.ChangesCommitPlaceholder())
		})
		if action.ActionIcon(c, lucide.FileText(), small(locales.CommitGenerateMessage())).
			Label(locales.CommitGenerateMessage()).Clicked() {
			m.generateCommitMessageFor(s)
		}
		canCommit := strings.TrimSpace(m.commitMsg) != "" && !m.committing
		if action.ActionIcon(c, lucide.GitCommitHorizontal(), small(locales.ChangesCommit())).
			Label(locales.ChangesCommit()).Disabled(!canCommit).Clicked() {
			m.doCommitChanges(s.ID, strings.TrimSpace(m.commitMsg))
		}
		if action.ActionIcon(c, lucide.Sparkles(), small(locales.ChangesAICommit())).
			Label(locales.ChangesAICommit()).Disabled(s.AtWork()).Clicked() {
			m.sendAICommitPrompt(s.ID)
		}
		if action.ActionIcon(c, lucide.GitPullRequest(), small(locales.PrCreateTitle())).
			Label(locales.PrCreateTitle()).Clicked() {
			m.openPRDialog(s)
		}
	})
}

func (m *Model) doCommitChanges(sessionID, message string) {
	done := func(sha string, err error) {
		m.committing = false
		if err != nil {
			slog.Warn("committing session changes failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.ChangesCommitFailed(), Type: feedback.ToastError})
			return
		}
		m.commitMsg = ""
		m.toast(feedback.ToastProps{Title: locales.ChangesCommitted(sha), Type: feedback.ToastSuccess})
		if s, ok := m.session(sessionID); ok {
			m.core.RefreshChanges(s)
		}
	}
	if m.post == nil {
		sha, err := m.core.CommitChanges(sessionID, message)
		done(sha, err)
		return
	}
	m.committing = true
	core, post := m.core, m.post
	m.background(func() {
		sha, err := core.CommitChanges(sessionID, message)
		post(func() { done(sha, err) })
	})
}

func (m *Model) sendAICommitPrompt(sessionID string) {
	if err := m.core.Send(sessionID, locales.ChangesAICommitPrompt()); err != nil {
		slog.Warn("sending AI commit prompt failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Type: feedback.ToastError})
		return
	}
	m.Refresh()
}
