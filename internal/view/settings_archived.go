package view

import (
	"errors"
	"log/slog"
	"strconv"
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

type archivedGroupKey string

// archivedSettings lists archived sessions grouped by their project directory,
// with collapsible folders, inline filtering, and optional visibility for
// internal workflow worker sessions.
func (m *Model) archivedSettings(c *ui.Context, tk *theme.Tokens) {
	groups, order, hiddenWF, wfRootIDs := m.archivedByProjectWithWF(m.settingsArchivedShowWF)
	totalRoots := 0
	for _, p := range order {
		totalRoots += len(groups[p])
	}

	settingsSection(c, tk, locales.SettingsArchived(), func() {
		ui.Text(c, locales.SettingsArchivedDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)

		if totalRoots > 3 || len(order) >= 2 || strings.TrimSpace(m.settingsArchivedQuery) != "" {
			field.Input(c, &m.settingsArchivedQuery, field.InputProps{
				Placeholder: locales.SettingsArchivedSearch(),
				Size:        theme.Small,
				Variant:     field.InputFilled,
				Prefix:      lucide.Search(),
			}).Label(locales.SettingsArchivedSearch())
		}

		if hiddenWF > 0 || m.settingsArchivedShowWF || len(wfRootIDs) > 0 {
			label := locales.SettingsArchivedShowWF(strconv.Itoa(hiddenWF))
			if m.settingsArchivedShowWF {
				label = locales.SettingsArchivedHideWF()
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				btn := ui.ButtonBase(c.Key(archivedGroupKey("toggle-wf"))).Label(label).
					Row().Gap(6).Padding(3, 8).Radius(tk.BorderRadiusSM).Background(tk.FillQuaternary).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if btn.Hovered() {
					btn.Background(tk.FillTertiary)
				}
				btn.Children(func() {
					ui.Icon(c, lucide.Workflow()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
					ui.Text(c, label).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
				})
				if btn.Clicked() {
					m.settingsArchivedShowWF = !m.settingsArchivedShowWF
				}
				if len(wfRootIDs) > 0 {
					clearLabel := locales.SettingsArchivedClearWF(strconv.Itoa(len(wfRootIDs)))
					if action.Button(c.Key(archivedGroupKey("clear-wf")), clearLabel, action.ButtonProps{
						Size: theme.Small,
					}).Disabled(m.settings.restoring != "").Clicked() {
						m.clearWorkflowArchives(wfRootIDs)
					}
				}
			})
		}

		if totalRoots == 0 {
			ui.Text(c, locales.SettingsArchivedEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			return
		}

		q := strings.ToLower(strings.TrimSpace(m.settingsArchivedQuery))
		shown := 0
		for _, proj := range order {
			entries := groups[proj]
			var matched []archivedRootEntry
			if q == "" {
				matched = entries
			} else {
				projName := strings.ToLower(m.projectDisplayName(proj) + " " + proj)
				projHit := proj != "" && strings.Contains(projName, q)
				for _, e := range entries {
					if projHit ||
						strings.Contains(strings.ToLower(sessionTitle(e.snap)), q) ||
						strings.Contains(strings.ToLower(providerName(e.snap.Provider)), q) {
						matched = append(matched, e)
					}
				}
			}
			if len(matched) == 0 {
				continue
			}
			shown += len(matched)

			// Skip the folder chrome when every archived entry has no recorded
			// directory and there is only this unnamed group.
			if proj == "" && len(order) == 1 {
				for _, e := range matched {
					m.archivedRow(c, tk, e.snap, e.agents)
				}
				continue
			}

			folded := q == "" && m.settingsArchivedFolded[proj]
			groupTitle := locales.SettingsArchivedOtherFolder()
			if proj != "" {
				groupTitle = m.projectDisplayName(proj)
			}
			colorName := ""
			if proj != "" {
				if env, ok := m.environmentFor(proj); ok {
					colorName = env.Color
				}
			}
			dotColor := projectTagColor(colorName, proj)
			if proj == "" {
				dotColor = tk.TextTertiary
			}

			ui.Column(c.Key(archivedGroupKey("grp:"+proj))).Gap(6).Padding(8, 10).
				Radius(tk.BorderRadius).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
				hdr := ui.ButtonBase(c.Key(archivedGroupKey("hdr:"+proj))).Label(groupTitle).
					Row().FillWidth().Gap(6).Padding(2, 2).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				hdr.Children(func() {
					chev := lucide.ChevronDown()
					if folded {
						chev = lucide.ChevronRight()
					}
					ui.Icon(c, chev).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
					ui.Box(c).Size(7, 7).Radius(4).Background(dotColor).Shrink(0)
					ui.Text(c, groupTitle).FontSize(12.5).FontWeight(600).TextColor(tk.Text).SingleLine().Shrink(0)
					if proj != "" {
						ui.Text(c, proj).Font("monospace").FontSize(10.5).TextColor(tk.TextTertiary).SingleLine().Grow(1).MinWidth(0)
					} else {
						ui.Spacer(c)
					}
					ui.Row(c).Padding(1, 6).Radius(8).Background(tk.FillTertiary).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, strconv.Itoa(len(matched))).Font("monospace").FontSize(10).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
					})
				})
				if hdr.Clicked() {
					if m.settingsArchivedFolded == nil {
						m.settingsArchivedFolded = map[string]bool{}
					}
					m.settingsArchivedFolded[proj] = !folded
				}
				if !folded {
					for _, e := range matched {
						m.archivedRow(c, tk, e.snap, e.agents)
					}
				}
			})
		}
		if shown == 0 {
			ui.Text(c, locales.SidebarNoMatch()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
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
			if !s.UpdatedAt.IsZero() {
				if age := formatRelativeAge(m.now().Sub(s.UpdatedAt)); age != "" {
					detail += " · " + age
				}
			}
			ui.Text(c, detail).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
		})
		preview := action.ActionIcon(c, lucide.Eye(), small(locales.SidebarArchivedPreview())).
			Label(locales.SidebarArchivedPreview() + " " + sessionTitle(s)).
			Disabled(m.settings.restoring != "")
		if preview.Clicked() {
			m.openArchivedPreview(s)
		}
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

func (m *Model) purgeSessionDraftState(id string) {
	delete(m.drafts, id)
	delete(m.attached, id)
	m.dropPastes(id)
	delete(m.composerBound, id)
	delete(m.composerLast, id)
	delete(m.pendingDraft, id)
}

func (m *Model) clearWorkflowArchives(ids []string) {
	if len(ids) == 0 {
		return
	}
	deleted := 0
	for _, id := range ids {
		if err := m.core.DeleteArchived(id); err == nil {
			deleted++
			m.purgeSessionDraftState(id)
			if m.previewArchived != nil && m.previewArchived.ID == id {
				m.closeArchivedPreview()
			}
		}
	}
	m.archivedCache = archivedIndexCache{}
	m.Refresh()
	if deleted > 0 {
		m.toast(feedback.ToastProps{
			Title: locales.SettingsArchivedClearedWF(strconv.Itoa(deleted)),
			Type:  feedback.ToastSuccess,
		})
	}
}

func (m *Model) deleteArchived(s agent.Snapshot) {
	if err := m.core.DeleteArchived(s.ID); err != nil {
		slog.Warn("deleting an archived session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.SettingsDeleteFailed(), Type: feedback.ToastError})
		return
	}
	m.purgeSessionDraftState(s.ID)
	if m.previewArchived != nil && m.previewArchived.ID == s.ID {
		m.closeArchivedPreview()
	}
	m.archivedCache = archivedIndexCache{}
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
