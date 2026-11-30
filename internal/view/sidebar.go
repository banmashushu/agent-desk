package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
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
			ui.Row(c).Padding(4, 8, 4, 12).Gap(2).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.SidebarSessions()).Grow(1).FontSize(tk.FontSizeSM).
					FontWeight(500).TextColor(tk.TextDescription)
				if m.environments() != nil {
					if action.ActionIcon(c, lucide.FolderPlus(), small(locales.EnvAddTitle())).Label(locales.EnvAddTitle()).Clicked() {
						m.openNewEnvironment()
					}
				}
				if action.ActionIcon(c, lucide.FolderInput(), small(locales.ImportButton())).Label(locales.ImportButton()).Clicked() {
					m.openImportDialog()
				}
				if action.ActionIcon(c, lucide.SquarePen(), small(locales.SidebarNewSession())).Clicked() {
					m.openNewSession()
				}
			})
			m.sidebarTools(c, tk)
			// Rows read this build's sessions, never a later Refresh's.
			items := m.sidebarItems()
			if len(items) == 0 && len(m.sessions) > 0 {
				ui.Text(c, locales.SidebarNoMatch()).Padding(12).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			}
			m.sessionList.Key = func(i int) any { return items[i].key() }
			ui.List(c, &m.sessionList, len(items), func(i int) {
				if items[i].row.ID == "" {
					m.projectHeading(c, tk, items[i].project)
					return
				}
				m.sessionRow(c, tk, items[i].row)
			}).Grow(1).Basis(0).PaddingX(4).Gap(2)
		})
	})
}

func (m *Model) sessionRow(c *ui.Context, tk *theme.Tokens, r sessionRow) {
	s := r.Snapshot
	active := s.ID == m.selected
	title := sessionTitle(s)
	// A child sits under its parent, indented a step for each level.
	// The row reads as its title, and says when it has news.
	name := title
	if m.unread(s) {
		name += ", " + locales.SessionUnread()
	}
	row := ui.ButtonBase(c).Label(name).Row().Height(48).Padding(0, 6, 0, 6+float32(r.depth)*16).Gap(8).AlignItems(ui.Center).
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
			label := ui.Text(c, title).TextColor(text).SingleLine()
			if m.unread(s) {
				label.FontWeight(600).TextColor(tk.Text)
			}
			ui.Text(c, providerName(s.Provider)+" · "+statusLabel(s.Status)).
				FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine()
		})
		waitingTag(c, s)
		if s.Pinned {
			ui.Icon(c, lucide.Pin()).FontSize(12).TextColor(tk.Primary).Shrink(0)
		}
		if m.unread(s) {
			ui.Box(c).Size(8, 8).Radius(4).Background(tk.Primary).Shrink(0)
		}
	})
	if row.Clicked() {
		m.Select(s.ID)
		m.showSession()
	}
}

// sidebarTools narrow the sessions: a search, and whose turn it is.
func (m *Model) sidebarTools(c *ui.Context, tk *theme.Tokens) {
	if len(m.sessions) == 0 {
		return
	}
	ui.Column(c).Padding(0, 8, 6, 8).Gap(6).Children(func() {
		field.Input(c, &m.sidebarQuery, field.InputProps{
			Placeholder: locales.SidebarSearch(), Size: theme.Small, Variant: field.InputFilled, Prefix: lucide.Search(),
		}).Label(locales.SidebarSearch())
		action.Segmented(c, &m.sidebarFilter, []string{
			locales.SidebarFilterAll(), locales.SidebarFilterAttention(), locales.SidebarFilterRunning(),
		}, action.SegmentedProps{Size: theme.Small, Block: true})
	})
}
