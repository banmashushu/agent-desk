package view

import (
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/app"
	"agent-desk/locales"
)

// worktreeSettings lists the sessions' worktrees, and removes those no
// session uses and nothing would be lost from.
func (m *Model) worktreeSettings(c *ui.Context, tk *theme.Tokens) {
	settingsSection(c, tk, locales.SettingsWorktrees(), func() {
		ui.Text(c, locales.SettingsWorktreesDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		switch {
		case m.settings.readFailed:
			ui.Text(c, locales.SettingsWorktreesReadFailed()).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
		case m.settings.loading && len(m.settings.worktrees) == 0:
			ui.Text(c, locales.SettingsWorktreesLoading()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		case len(m.settings.worktrees) == 0:
			ui.Text(c, locales.SettingsWorktreesEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		}
		if len(m.settings.worktrees) > 0 {
			inUse, cleanable, dirty := 0, m.unusedWorktrees(), 0
			for _, w := range m.settings.worktrees {
				if w.SessionID != "" && !w.Archived {
					inUse++
				} else if w.Dirty || w.Stray {
					dirty++
				}
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				display.Tag(c, locales.SettingsWorktreesSummary(strconv.Itoa(len(m.settings.worktrees)), strconv.Itoa(inUse), strconv.Itoa(cleanable)), display.TagProps{Size: theme.Small})
				if dirty > 0 {
					display.Tag(c, locales.SettingsWorktreesDirtyCount(strconv.Itoa(dirty)), display.TagProps{Size: theme.Small, Color: display.TagOrange})
				}
			})
		}
		// Group worktrees by repository so multi-repo users see which project owns each worktree.
		var repoOrder []string
		byRepo := map[string][]app.WorktreeInfo{}
		for _, w := range m.settings.worktrees {
			repo := filepath.Clean(w.Repo)
			if w.Repo == "" {
				repo = ""
			}
			if _, ok := byRepo[repo]; !ok {
				repoOrder = append(repoOrder, repo)
			}
			byRepo[repo] = append(byRepo[repo], w)
		}
		for _, repo := range repoOrder {
			if len(repoOrder) > 1 && repo != "" {
				ui.Text(c, m.projectDisplayName(repo)).FontSize(11.5).FontWeight(600).TextColor(tk.TextDescription).Padding(4, 0, 0, 0)
			}
			for _, w := range byRepo[repo] {
				worktreeRow(c, tk, w)
			}
		}
		ui.Row(c).Gap(8).Children(func() {
			refresh := action.Button(c, locales.SettingsWorktreesRefresh(), action.ButtonProps{}).Disabled(m.settings.loading)
			if refresh.Clicked() {
				m.loadWorktrees()
			}
			n := m.unusedWorktrees()
			clean := action.Button(c, locales.SettingsWorktreesClean(strconv.Itoa(n)), action.ButtonProps{}).
				Disabled(n == 0 || m.settings.cleaning || m.settings.loading)
			if clean.Clicked() {
				m.settings.confirmingClean = true
			}
		})
	})
}

func worktreeRow(c *ui.Context, tk *theme.Tokens, w app.WorktreeInfo) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Key(itemKey(w.Path)).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, filepath.Base(w.Path)).TextColor(tk.Text).SingleLine()
			if w.Branch != "" {
				ui.Text(c, w.Branch).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
			}
		})
		title := w.Session
		if title == "" {
			title = locales.SessionUntitled()
		}
		switch {
		case w.SessionID != "" && !w.Archived:
			display.Tag(c, locales.SettingsWorktreeInUse(title), display.TagProps{Color: display.TagBlue})
		case w.Dirty:
			display.Tag(c, locales.SettingsWorktreeDirty(), display.TagProps{Color: display.TagOrange})
		case w.Stray:
			display.Tag(c, locales.SettingsWorktreeDetached(), display.TagProps{Color: display.TagOrange})
		case w.Archived:
			display.Tag(c, locales.SettingsWorktreeArchived(title), display.TagProps{})
		default:
			display.Tag(c, locales.SettingsWorktreeUnused(), display.TagProps{})
		}
	})
}

// cleanDialog asks before removing the unused worktrees.
func (m *Model) cleanDialog(c *ui.Context) {
	n := strconv.Itoa(m.unusedWorktrees())
	ok := feedback.Modal(c, &m.settings.confirmingClean, feedback.ModalProps{
		Title:      locales.SettingsWorktreesClean(n),
		OkText:     locales.SettingsWorktreesConfirm(),
		CancelText: locales.QuitCancel(),
	}, func() {
		ui.Text(c, locales.SettingsWorktreesDesc())
	})
	if ok {
		m.settings.confirmingClean = false
		m.cleanWorktrees()
	}
}
