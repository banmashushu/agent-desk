package view

import (
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// ArchiveSelected archives the selected session, when it is one the user
// started and it shows.
func (m *Model) ArchiveSelected() {
	s, ok := m.Selected()
	if !ok || !m.standsAlone(s) || m.pageOpen() {
		return
	}
	m.archive(s)
}

// standsAlone reports whether s is listed as a session of its own: one the
// user started, or one whose parent is gone.
func (m *Model) standsAlone(s agent.Snapshot) bool {
	return s.ParentID == "" || !slices.ContainsFunc(m.sessions, func(p agent.Snapshot) bool { return p.ID == s.ParentID })
}

// archive puts away a session with the agents it started, off the main
// thread, as it waits for the archive's turn; then it says how that went.
func (m *Model) archive(s agent.Snapshot) {
	if m.post == nil {
		m.archived(s, m.core.Archive(s.ID))
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		err := core.Archive(s.ID)
		post(func() { m.archived(s, err) })
	})
}

func (m *Model) archived(s agent.Snapshot, err error) {
	switch {
	case err == nil:
		m.toast(feedback.ToastProps{Title: locales.Archived(sessionTitle(s)), Description: locales.ArchivedDetail(), Type: feedback.ToastSuccess})
		m.Refresh()
	case errors.Is(err, app.ErrBusy):
		m.toast(feedback.ToastProps{Title: locales.ArchiveBusy(), Type: feedback.ToastWarning})
	default:
		slog.Warn("archiving a session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ArchiveFailed(), Type: feedback.ToastError})
	}
}

// titleEditor shows the session's title; a double click, or Enter while it
// has the focus, edits it.
func (m *Model) titleEditor(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	title := sessionTitle(s)
	if !ui.EditableText(c, &title).FontWeight(600).TextColor(tk.Text).SingleLine().MinWidth(60).Shrink(1).Changed() {
		return
	}
	if strings.TrimSpace(title) == "" || title == sessionTitle(s) {
		return
	}
	if err := m.core.Rename(s.ID, title); err != nil {
		slog.Warn("renaming a session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.RenameFailed(), Type: feedback.ToastError})
		return
	}
	m.Refresh()
}

// treeBusy reports whether the session id, or one under it, is at work.
func treeBusy(sessions []agent.Snapshot, id string) bool {
	busy := false
	for _, r := range subtree(sessions, id) {
		busy = busy || r.Status.Busy()
	}
	return busy
}

// subtree is the session id and the sessions under it.
func subtree(sessions []agent.Snapshot, id string) []agent.Snapshot {
	kids := map[string][]agent.Snapshot{}
	var out []agent.Snapshot
	for _, s := range sessions {
		if s.ID == id {
			out = append(out, s)
		} else if s.ParentID != "" {
			kids[s.ParentID] = append(kids[s.ParentID], s)
		}
	}
	for i := 0; i < len(out); i++ {
		out = append(out, kids[out[i].ID]...)
	}
	return out
}

// toast shows a toast on the next frame.
func (m *Model) toast(p feedback.ToastProps) { m.toasts = append(m.toasts, p) }

// showToasts shows the toasts noted outside the build.
func (m *Model) showToasts(c *ui.Context) {
	for _, p := range m.toasts {
		feedback.ShowToast(c, p)
	}
	m.toasts = nil
}
