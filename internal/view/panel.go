package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

// sidePanel is the right panel: quota and reset cards, and the session's
// changes. Both are placeholders until the engine reports them.
func (m *Model) sidePanel(c *ui.Context, tk *theme.Tokens) {
	layout.DraggablePanel(c, &m.panelWidth, &m.panelOpen, layout.DraggablePanelProps{
		Placement: layout.Right,
		MinSize:   260,
		MaxSize:   520,
		NoToggle:  true,
		NoBorder:  true,
	}, func() {
		ui.Column(c).Fill().Padding(0, 8, 8, 0).Gap(8).Children(func() {
			panelSection(c, tk, locales.PanelQuota(), locales.PanelQuotaPending())
			panelSection(c, tk, locales.PanelChanges(), locales.PanelChangesEmpty())
		})
	})
}

func panelSection(c *ui.Context, tk *theme.Tokens, title, body string) {
	ui.Column(c).Padding(12).Gap(8).Radius(tk.BorderRadiusLG).Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).Children(func() {
		ui.Text(c, title).FontWeight(600).TextColor(tk.Text)
		ui.Text(c, body).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
	})
}
