package view

import (
	"errors"
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// ArchiveSelected archives the selected session, when it shows.
func (m *Model) ArchiveSelected() {
	s, ok := m.Selected()
	if !ok || m.pageOpen() {
		return
	}
	m.archive(s)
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
		wasSelected := m.selected == s.ID
		m.toast(feedback.ToastProps{Title: locales.Archived(sessionTitle(s)), Description: locales.ArchivedDetail(), Type: feedback.ToastSuccess})
		m.Refresh()
		if wasSelected && s.ParentID != "" {
			if _, ok := m.session(s.ParentID); ok {
				m.Select(s.ParentID)
			}
		}
	case errors.Is(err, app.ErrBusy):
		m.toast(feedback.ToastProps{Title: locales.ArchiveBusy(), Type: feedback.ToastWarning})
	default:
		slog.Warn("archiving a session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.ArchiveFailed(), Type: feedback.ToastError})
	}
}

// titleEditor shows the session's title with both double-click inline editing
// and a lightweight pencil button beside it.
func (m *Model) titleEditor(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if m.renamingSessionID == s.ID {
		ui.Row(c).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
			inp := field.Input(c.Key("session-rename-inp:"+s.ID), &m.renameSessionText, field.InputProps{
				Size:        theme.Small,
				Placeholder: locales.SlashRename(),
			}).Width(240).MinWidth(120).Shrink(1).Label(locales.SlashRename())
			if m.renameSessionFocus {
				m.renameSessionFocus = false
				inp.Focus()
			}
			if inp.Submitted() {
				m.commitSessionRename(s, m.renameSessionText)
				return
			}
			if c.Shortcut(0, ui.KeyEscape) {
				m.renamingSessionID = ""
				m.renameSessionFocus = false
				return
			}
			if action.ActionIcon(c.Key("session-rename-save:"+s.ID), lucide.Check(), small(locales.WfCanvasSave())).Label(locales.WfCanvasSave()).Shrink(0).Clicked() {
				m.commitSessionRename(s, m.renameSessionText)
				return
			}
			if action.ActionIcon(c.Key("session-rename-cancel:"+s.ID), lucide.X(), small(locales.ConfirmCancel())).Label(locales.ConfirmCancel()).Shrink(0).Clicked() {
				m.renamingSessionID = ""
				m.renameSessionFocus = false
			}
		})
		return
	}

	title := sessionTitle(s)
	ui.Row(c).Gap(4).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
		if ui.EditableText(c, &title).FontWeight(600).TextColor(tk.Text).SingleLine().MinWidth(60).Shrink(1).Changed() {
			m.commitSessionRename(s, title)
			return
		}
		if action.ActionIcon(c.Key("session-rename-btn:"+s.ID), lucide.Pencil(), small(locales.SlashRename())).Label(locales.SlashRename()).Shrink(0).Clicked() {
			m.renamingSessionID = s.ID
			m.renameSessionText = sessionTitle(s)
			m.renameSessionFocus = true
		}
	})
}

func (m *Model) commitSessionRename(s agent.Snapshot, raw string) {
	m.renamingSessionID = ""
	m.renameSessionFocus = false
	title := strings.TrimSpace(raw)
	if title == "" || title == sessionTitle(s) {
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
		busy = busy || r.AtWork()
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
