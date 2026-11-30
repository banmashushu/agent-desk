package view

import (
	"errors"
	"log/slog"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// mergeButton offers to bring an agent's changes, from its own worktree,
// into this session's folder, once the agent is done.
func (m *Model) mergeButton(c *ui.Context, k agent.Snapshot) {
	if k.Worktree == "" || k.Status.Busy() {
		return
	}
	b := action.ActionIcon(c, lucide.GitMerge(), small(locales.MergeChild())).Label(locales.MergeChild() + " " + sessionTitle(k)).
		Disabled(m.merging != "")
	if b.Clicked() {
		m.confirmMerge = k.ID
	}
}

// mergeDialog asks before merging, saying what a merge does.
func (m *Model) mergeDialog(c *ui.Context, tk *theme.Tokens) {
	if m.confirmMerge == "" {
		return
	}
	k, ok := m.session(m.confirmMerge)
	if !ok {
		m.confirmMerge = ""
		return
	}
	open := true
	yes := feedback.Modal(c, &open, feedback.ModalProps{
		Title: locales.MergeTitle(sessionTitle(k)), OkText: locales.MergeConfirm(), CancelText: locales.QuitCancel(),
	}, func() {
		ui.Text(c, locales.MergeBody()).TextColor(tk.TextSecondary)
	})
	if !open || yes {
		m.confirmMerge = ""
	}
	if yes {
		m.merge(k)
	}
}

// merge runs git off the main thread, then says how it went.
func (m *Model) merge(k agent.Snapshot) {
	if m.post == nil {
		n, err := m.core.MergeChild(k.ID)
		m.merged(n, err)
		return
	}
	m.merging = k.ID
	core, post := m.core, m.post
	m.background(func() {
		n, err := core.MergeChild(k.ID)
		post(func() { m.merged(n, err) })
	})
}

func (m *Model) merged(n int, err error) {
	m.merging = ""
	switch {
	case err == nil:
		m.toast(feedback.ToastProps{Title: locales.Merged(strconv.Itoa(n)), Type: feedback.ToastSuccess})
		m.Refresh()
	case errors.Is(err, app.ErrMergeConflict):
		m.toast(feedback.ToastProps{Title: locales.MergeFailed(), Description: locales.MergeConflict(), Type: feedback.ToastWarning})
	case errors.Is(err, app.ErrNothingToMerge):
		m.toast(feedback.ToastProps{Title: locales.MergeNothing(), Type: feedback.ToastInfo})
	default:
		slog.Warn("merging an agent's changes failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.MergeFailed(), Type: feedback.ToastError})
	}
}

// session finds a session by its ID.
func (m *Model) session(id string) (agent.Snapshot, bool) {
	for _, s := range m.sessions {
		if s.ID == id {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}
