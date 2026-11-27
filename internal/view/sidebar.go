package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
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
			ui.Text(c, locales.SidebarSessions()).Padding(8, 12).FontSize(tk.FontSizeSM).
				FontWeight(500).TextColor(tk.TextDescription)
			// Rows read this build's sessions, never a later Refresh's.
			sessions := m.sessions
			m.sessionList.Key = func(i int) any { return sessionKey(sessions[i].ID) }
			ui.List(c, &m.sessionList, len(sessions), func(i int) {
				m.sessionRow(c, tk, sessions[i])
			}).Grow(1).Basis(0).PaddingX(4).Gap(2)
		})
	})
}

func (m *Model) sessionRow(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	active := s.ID == m.selected
	row := ui.ButtonBase(c).Label(s.Title).Row().Height(48).PaddingX(6).Gap(8).AlignItems(ui.Center).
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
			ui.Text(c, s.Title).TextColor(text).SingleLine()
			ui.Text(c, providerName(s.Provider)+" · "+statusLabel(s.Status)).
				FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
		})
	})
	if row.Clicked() {
		m.Select(s.ID)
	}
}
