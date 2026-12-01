package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// sidePanel is the right panel: a line of quota that opens it in full, plus
// tabbed changes, workspace files, and live embedded web preview.
func (m *Model) sidePanel(c *ui.Context, tk *theme.Tokens) {
	layout.DraggablePanel(c, &m.panelWidth, &m.panelOpen, layout.DraggablePanelProps{
		Placement: layout.Right,
		MinSize:   260,
		MaxSize:   820,
		NoToggle:  true,
		NoBorder:  true,
	}, func() {
		ui.Column(c).Fill().Padding(0, 8, 8, 0).Gap(8).Children(func() {
			s, _ := m.Selected()
			ui.Column(c).Shrink(0).Gap(8).Children(func() {
				m.quotaSummary(c, tk)
				m.panelTabBar(c, tk, s)
			})
			if m.fileTree.tab == panelTabPreview && m.webPreview.active {
				m.webPreviewSection(c, tk)
				return
			}
			ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(8).Children(func() {
				if m.fileTree.tab == panelTabFiles {
					m.fileTreeSection(c, tk, s)
					return
				}
				m.changesSection(c, tk)
				m.mcpSection(c, tk)
			})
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
