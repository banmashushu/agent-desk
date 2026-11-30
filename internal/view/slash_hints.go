package view

import (
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
)

// composerKey keys the composer's place in the chat column.
type composerKey string

// slashFits are the commands whose name starts as the draft does, while
// the draft is a command's name and nothing more.
func (m *Model) slashFits(s agent.Snapshot) []slashCommand {
	text := *m.draft(s.ID)
	if !strings.HasPrefix(text, "/") || strings.IndexFunc(text, unicode.IsSpace) >= 0 {
		return nil
	}
	typed := strings.ToLower(text[1:])
	var fits []slashCommand
	for _, cmd := range m.slashCommands(s) {
		if strings.HasPrefix(cmd.name, typed) {
			fits = append(fits, cmd)
		}
	}
	return fits
}

// slashHints list the commands the draft fits, above the composer; a click
// puts one in the composer.
func (m *Model) slashHints(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	fits := m.slashFits(s)
	if len(fits) == 0 {
		return
	}
	ui.Column(c).Margin(0, 16, 6, 16).Padding(4).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.BgElevated).Children(func() {
		for _, cmd := range fits {
			m.slashHint(c.Key(itemKey("/"+cmd.name)), tk, s.ID, cmd)
		}
	})
}

func (m *Model) slashHint(c *ui.Context, tk *theme.Tokens, id string, cmd slashCommand) {
	row := ui.ButtonBase(c).Label(cmd.usage()).Row().Gap(10).Padding(4, 8).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillTertiary)
	}
	row.Children(func() {
		ui.Text(c, cmd.usage()).Font("monospace").FontSize(12).TextColor(tk.Text)
		ui.Text(c, cmd.desc).FontSize(12).TextColor(tk.TextDescription).SingleLine()
	})
	if row.Clicked() {
		*m.draft(id) = "/" + cmd.name + " "
	}
}
