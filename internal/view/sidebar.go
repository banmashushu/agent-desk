package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

func (m *Model) sidebar(c *ui.Context, tk *theme.Tokens) {
	layout.DraggablePanel(c, &m.sidebarWidth, &m.sidebarOpen, layout.DraggablePanelProps{
		Placement: layout.Left,
		MinSize:   220,
		MaxSize:   400,
		NoToggle:  true,
		NoBorder:  true,
	}, func() {
		ui.Column(c).Fill().TextColor(tk.TextSecondary).Children(func() {
			ui.Row(c).Padding(4, 8, 4, 12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.SidebarSessions()).Grow(1).FontSize(tk.FontSizeSM).
					FontWeight(500).TextColor(tk.TextDescription)
				if action.ActionIcon(c, lucide.SquarePen(), small(locales.SidebarNewSession())).Clicked() {
					m.openNewSession()
				}
			})
			// Rows read this build's sessions, never a later Refresh's.
			rows := treeRows(m.sessions)
			m.sessionList.Key = func(i int) any { return sessionKey(rows[i].ID) }
			ui.List(c, &m.sessionList, len(rows), func(i int) {
				m.sessionRow(c, tk, rows[i])
			}).Grow(1).Basis(0).PaddingX(4).Gap(2)
		})
	})
}

func (m *Model) sessionRow(c *ui.Context, tk *theme.Tokens, r sessionRow) {
	s := r.Snapshot
	active := s.ID == m.selected
	title := sessionTitle(s)
	// A child sits under its parent, indented a step for each level.
	row := ui.ButtonBase(c).Label(title).Row().Height(48).Padding(0, 6, 0, 6+float32(r.depth)*16).Gap(8).AlignItems(ui.Center).
		Justify(ui.Start).Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
	if active {
		row.Background(tk.FillSecondary)
	}
	row.Children(func() {
		display.AgentAvatar(c, display.AgentAvatarProps{
			Seed:  s.ID,
			Name:  providerName(s.Provider),
			Size:  28,
			State: avatarState(s.Status),
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			text := tk.TextSecondary
			if active {
				text = tk.Text
			}
			ui.Text(c, title).TextColor(text).SingleLine()
			ui.Text(c, providerName(s.Provider)+" · "+statusLabel(s.Status)).
				FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
		})
		waitingTag(c, s)
	})
	if row.Clicked() {
		m.Select(s.ID)
		m.settingsOpen = false
	}
}
