package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// sidePanel is the right panel: a single unified floating sheet matching the
// central content card, using crisp 1px hairlines instead of nested card boxes
// to separate quota, tabs, changes/files/preview, and MCP status.
func (m *Model) sidePanel(c *ui.Context, tk *theme.Tokens) {
	layout.DraggablePanel(c, &m.panelWidth, &m.panelOpen, layout.DraggablePanelProps{
		Placement: layout.Right,
		MinSize:   260,
		MaxSize:   820,
		NoToggle:  true,
		NoBorder:  true,
	}, func() {
		edge := tk.Border
		if tk.Dark {
			edge = tk.BorderSecondary
		}
		ui.Box(c).Fill().Padding(0, 8, 8, 0).Children(func() {
			ui.Column(c).Fill().Radius(tk.BorderRadiusLG).Background(tk.BgContainer).
				Border(1, edge).Clip().Children(func() {
				s, _ := m.Selected()
				ui.Column(c).Shrink(0).Children(func() {
					ui.Box(c).Padding(8, 10, 6, 10).Children(func() {
						m.panelTabBar(c, tk, s)
					})
					ui.Box(c).Height(1).Background(tk.BorderSecondary)
				})
				if m.fileTree.tab == panelTabPreview && m.webPreview.active {
					m.webPreviewSection(c, tk)
					return
				}
				if m.fileTree.tab == panelTabHelper {
					m.panelHelperSection(c, tk, s)
					return
				}
				ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Children(func() {
					switch m.fileTree.tab {
					case panelTabFiles:
						ui.Box(c).Padding(6, 6, 10, 6).Children(func() {
							m.fileTreeSection(c, tk, s)
						})
					case panelTabBranch:
						m.panelBranchSection(c, tk, s)
					case panelTabTasks:
						m.panelTasksSection(c, tk, s)
					case panelTabPorts:
						m.panelPortsSection(c, tk)
					default:
						m.changesSection(c, tk)
						m.mcpSection(c, tk)
					}
				})
			})
		})
	})
}

func panelSection(c *ui.Context, tk *theme.Tokens, title, body string) {
	ui.Column(c).Padding(12).Gap(6).Children(func() {
		ui.Text(c, title).FontWeight(600).TextColor(tk.Text)
		ui.Text(c, body).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
	})
}
