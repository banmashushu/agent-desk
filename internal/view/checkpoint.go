package view

import (
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

type checkpointReq struct {
	sessionID string
	ref       string
	prompt    string
}

func (m *Model) requestCheckpointRevert(sessionID, ref, prompt string) {
	p := strings.TrimSpace(prompt)
	if r := []rune(p); len(r) > 60 {
		p = string(r[:60]) + "…"
	}
	m.checkpointTarget = checkpointReq{sessionID: sessionID, ref: ref, prompt: p}
}

func (m *Model) checkpointConfirmDialog(c *ui.Context, tk *theme.Tokens) {
	open := m.checkpointTarget.ref != ""
	req := linger(m, "checkpoint", m.checkpointTarget, open)
	yes := feedback.Modal(c, &open, feedback.ModalProps{
		Title:      locales.CheckpointRevertTitle(),
		OkText:     locales.CheckpointRevertConfirm(),
		CancelText: locales.QuitCancel(),
	}, func() {
		ui.Text(c, locales.CheckpointRevertBody(req.prompt)).TextColor(tk.TextSecondary)
	})
	if !open || yes {
		m.checkpointTarget = checkpointReq{}
	}
	if yes && req.ref != "" {
		m.doRestoreCheckpoint(req)
	}
}

func (m *Model) doRestoreCheckpoint(req checkpointReq) {
	done := func(err error) {
		if err != nil {
			slog.Warn("restoring checkpoint failed", "ref", req.ref, "error", err)
			m.toast(feedback.ToastProps{Title: locales.CheckpointRevertFailed(), Type: feedback.ToastError})
			return
		}
		m.toast(feedback.ToastProps{Title: locales.CheckpointReverted(), Type: feedback.ToastSuccess})
		if s, ok := m.session(req.sessionID); ok {
			m.core.RefreshChanges(s)
		}
	}
	if m.post == nil {
		done(m.core.RestoreCheckpoint(req.sessionID, req.ref))
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		err := core.RestoreCheckpoint(req.sessionID, req.ref)
		post(func() { done(err) })
	})
}
