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

// archivedSettings lists the archived sessions the user started, each with
// a button that brings it back.
func (m *Model) archivedSettings(c *ui.Context, tk *theme.Tokens) {
	archived := m.core.ArchivedSessions()
	settingsSection(c, tk, locales.SettingsArchived(), func() {
		ui.Text(c, locales.SettingsArchivedDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		roots := 0
		for _, s := range archived {
			// One whose parent is archived too comes back with it.
			if s.ParentID != "" && inSnapshotList(archived, s.ParentID) {
				continue
			}
			roots++
			m.archivedRow(c, tk, s, len(subtree(archived, s.ID))-1)
		}
		if roots == 0 {
			ui.Text(c, locales.SettingsArchivedEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		}
	})
}

func (m *Model) archivedRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, agents int) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Key(sessionKey(s.ID)).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, sessionTitle(s)).TextColor(tk.Text).SingleLine()
			detail := providerName(s.Provider)
			if agents > 0 {
				detail += " · " + locales.SettingsArchivedAgents(strconv.Itoa(agents))
			}
			ui.Text(c, detail).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
		})
		restore := action.Button(c, locales.SettingsRestore(), action.ButtonProps{}).Disabled(m.settings.restoring != "")
		if restore.Clicked() {
			m.restore(s)
		}
		del := action.ActionIcon(c, lucide.Trash2(), small(locales.SettingsDeleteArchived())).
			Label(locales.SettingsDeleteArchived() + " " + sessionTitle(s)).
			Disabled(m.settings.restoring != "")
		if del.Clicked() {
			m.deleteArchived(s)
		}
	})
}

func (m *Model) deleteArchived(s agent.Snapshot) {
	if err := m.core.DeleteArchived(s.ID); err != nil {
		slog.Warn("deleting an archived session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.SettingsDeleteFailed(), Type: feedback.ToastError})
		return
	}
	m.toast(feedback.ToastProps{Title: locales.SettingsDeleted(sessionTitle(s)), Type: feedback.ToastSuccess})
	m.Refresh()
}

// restore brings an archived session back off the main thread, as making
// its worktrees again runs git.
func (m *Model) restore(s agent.Snapshot) {
	if m.settings.restoring != "" || m.post == nil {
		return
	}
	m.settings.restoring = s.ID
	core, post := m.core, m.post
	m.background(func() {
		err := core.Unarchive(s.ID)
		post(func() {
			m.settings.restoring = ""
			m.restored(s, err)
		})
	})
}

func (m *Model) restored(s agent.Snapshot, err error) {
	switch {
	case err == nil:
		m.toast(feedback.ToastProps{Title: locales.SettingsRestored(sessionTitle(s)), Type: feedback.ToastSuccess})
	case errors.Is(err, app.ErrWorktreeNotRestored):
		m.toast(feedback.ToastProps{Title: locales.SettingsRestoreNoWorktree(), Description: sessionTitle(s), Type: feedback.ToastWarning})
	default:
		slog.Warn("restoring a session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.SettingsRestoreFailed(), Type: feedback.ToastError})
		return
	}
	m.Refresh()
	m.loadWorktrees()
}

func inSnapshotList(list []agent.Snapshot, id string) bool {
	for _, s := range list {
		if s.ID == id {
			return true
		}
	}
	return false
}
