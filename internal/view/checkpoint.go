package view

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

type checkpointReq struct {
	sessionID string
	ref       string
	prompt    string
	loading   bool
	files     []gitx.FileChange
	diffErr   bool
}

func (m *Model) requestCheckpointRevert(sessionID, ref, prompt string) {
	p := strings.TrimSpace(prompt)
	if r := []rune(p); len(r) > 60 {
		p = string(r[:60]) + "…"
	}
	m.checkpointTarget = checkpointReq{sessionID: sessionID, ref: ref, prompt: p, loading: true}
	finish := func(files []gitx.FileChange, err error) {
		if m.checkpointTarget.ref != ref || m.checkpointTarget.sessionID != sessionID {
			return
		}
		m.checkpointTarget.loading = false
		if err != nil {
			m.checkpointTarget.diffErr = true
			return
		}
		m.checkpointTarget.files = files
	}
	if m.post == nil {
		files, err := m.core.DiffCheckpoint(sessionID, ref)
		finish(files, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		files, err := core.DiffCheckpoint(sessionID, ref)
		post(func() { finish(files, err) })
	})
}

func (m *Model) checkpointConfirmDialog(c *ui.Context, tk *theme.Tokens) {
	open := m.checkpointTarget.ref != ""
	req := linger(m, "checkpoint", m.checkpointTarget, open)
	yes := feedback.Modal(c, &open, feedback.ModalProps{
		Title:      locales.CheckpointRevertTitle(),
		Width:      520,
		OkText:     locales.CheckpointRevertConfirm(),
		CancelText: locales.QuitCancel(),
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			ui.Text(c, locales.CheckpointRevertBody(req.prompt)).TextColor(tk.TextSecondary)
			switch {
			case req.loading:
				ui.Text(c, locales.ChangesLoading()).FontSize(12).TextColor(tk.TextDescription)
			case len(req.files) > 0:
				ui.Column(c).Gap(4).Padding(8, 10).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					ui.Scroll(c).MaxHeight(180).Gap(4).Children(func() {
						for _, f := range req.files {
							ui.Row(c.Key(diffFileKey("cp:"+f.Path))).Gap(6).AlignItems(ui.Center).Children(func() {
								display.Tag(c, string(f.Status), display.TagProps{Size: theme.Small}).Shrink(0)
								ui.Text(c, f.Path).Grow(1).MinWidth(0).Font("monospace").FontSize(12).TextColor(tk.Text).SingleLine()
								if f.Added > 0 {
									ui.Text(c, fmt.Sprintf("+%d", f.Added)).Font("monospace").FontSize(11).TextColor(tk.SuccessText).Shrink(0)
								}
								if f.Deleted > 0 {
									ui.Text(c, fmt.Sprintf("-%d", f.Deleted)).Font("monospace").FontSize(11).TextColor(tk.ErrorText).Shrink(0)
								}
							})
						}
					})
				})
			case !req.diffErr && req.ref != "":
				ui.Text(c, locales.PanelChangesEmpty()).FontSize(12).TextColor(tk.TextDescription)
			}
		})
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
