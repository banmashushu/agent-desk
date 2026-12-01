package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/buildinfo"
	"agent-desk/locales"
)

// aboutSettings shows Agent Desk's version, embedded git commit/build time,
// runtime info, and a one-click diagnostics copy action.
func (m *Model) aboutSettings(c *ui.Context, tk *theme.Tokens) {
	info := buildinfo.Current()
	settingsSection(c, tk, locales.SettingsAbout(), func() {
		aboutRow(c, tk, locales.AboutVersion(), "v"+info.Version)
		if info.Commit != "" {
			commit := info.ShortCommit
			if info.Dirty {
				commit += " (modified)"
			}
			aboutRow(c, tk, locales.AboutCommit(), commit)
		}
		aboutRow(c, tk, locales.AboutBuildTime(), info.ShortBuildTime())
		aboutRow(c, tk, locales.AboutGoVersion(), info.GoVersion+" · "+info.OS+"/"+info.Arch)
		ui.Row(c).Padding(4, 0, 0, 0).AlignItems(ui.Center).Children(func() {
			if action.Button(c, locales.AboutCopyDiag(), action.ButtonProps{Size: theme.Small}).Clicked() {
				var claude, codex, agy, git string
				if m.settings.hooks != nil {
					t := m.settings.hooks.InUse
					claude, codex, agy, git = t.Claude, t.Codex, t.Antigravity, t.Git
				}
				c.WriteClipboard(info.Diagnostics(claude, codex, agy, git))
				feedback.ShowToast(c, feedback.ToastProps{Title: locales.AboutCopiedDiag(), Type: feedback.ToastSuccess})
			}
		})
	})
}

func aboutRow(c *ui.Context, tk *theme.Tokens, label, val string) {
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).Width(100).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, val).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).Selectable()
	})
}
