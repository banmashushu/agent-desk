package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// sidePanel is the right panel: a line of quota that opens it in full, and
// the session's changes, which get the room.
func (m *Model) sidePanel(c *ui.Context, tk *theme.Tokens) {
	layout.DraggablePanel(c, &m.panelWidth, &m.panelOpen, layout.DraggablePanelProps{
		Placement: layout.Right,
		MinSize:   260,
		MaxSize:   520,
		NoToggle:  true,
		NoBorder:  true,
	}, func() {
		ui.Scroll(c).Fill().Padding(0, 8, 8, 0).Gap(8).Children(func() {
			m.quotaSummary(c, tk)
			if s, ok := m.Selected(); ok && s.Cwd != "" {
				m.panelTabBar(c, tk, s)
				if m.fileTree.tab == panelTabFiles {
					m.fileTreeSection(c, tk, s)
					return
				}
			}
			m.changesSection(c, tk)
			m.mcpSection(c, tk)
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
