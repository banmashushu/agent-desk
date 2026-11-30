package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

// OpenShortcuts shows the keyboard shortcuts cheat sheet.
func (m *Model) OpenShortcuts() { m.shortcutsOpen = true }

type shortcutEntry struct {
	keys  string
	label string
}

func (m *Model) shortcutsModal(c *ui.Context, tk *theme.Tokens) {
	if !m.shortcutsOpen {
		return
	}
	entries := []shortcutEntry{
		{"⌘ K", locales.PaletteTitle()},
		{"⌘ N", locales.MenuNewSession()},
		{"⌘ \\", locales.MenuToggleSplit()},
		{"⌘ J", locales.MenuToggleTerminal()},
		{"⇧ ⌘ G", locales.MenuGitTree()},
		{"⌘ 1–9", locales.ShortcutsJumpSession()},
		{"⌘ F", locales.MenuFind()},
		{"⌘ B", locales.MenuToggleSidebar()},
		{"⌥ ⌘ B", locales.MenuTogglePanel()},
		{"⌘ ,", locales.MenuSettings()},
		{"⌘ .", locales.MenuStop()},
		{"⇧ ⌘ I", locales.MenuInbox()},
		{"⇧ ⌘ O", locales.MenuOverview()},
		{"⌥ ⌘ ↑ / ↓", locales.ShortcutsSwitchSession()},
		{"⌘ /", locales.MenuShortcuts()},
		{"/  $  @", locales.ShortcutsComposerTriggers()},
		{"Enter / ⇧ Enter", locales.ShortcutsComposerSend()},
	}
	feedback.Modal(c, &m.shortcutsOpen, feedback.ModalProps{
		Title:    locales.ShortcutsTitle(),
		Width:    480,
		NoFooter: true,
	}, func() {
		ui.Scroll(c).MaxHeight(420).Gap(6).Children(func() {
			for _, e := range entries {
				ui.Row(c).Padding(4, 2).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Text(c, e.label).Grow(1).FontSize(tk.FontSizeSM).TextColor(tk.Text)
					display.Tag(c, e.keys, display.TagProps{Size: theme.Small}).Shrink(0)
				})
			}
		})
	})
}
