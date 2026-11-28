package view

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

const inboxWidth = 440

// waitingSessions are the sessions with actions waiting for the user, in
// the sidebar's order, and how many actions wait in all.
func waitingSessions(sessions []agent.Snapshot) ([]agent.Snapshot, int) {
	var out []agent.Snapshot
	total := 0
	for _, r := range treeRows(sessions) {
		if n := len(r.Approvals); n > 0 {
			out = append(out, r.Snapshot)
			total += n
		}
	}
	return out, total
}

// inboxButton opens the inbox; its badge counts what waits in every session.
func (m *Model) inboxButton(c *ui.Context) {
	_, total := waitingSessions(m.sessions)
	clicked := false
	feedback.Badge(c, feedback.BadgeProps{Count: total, Small: true}, func() {
		clicked = action.ActionIcon(c, lucide.Inbox(), small(locales.TitleBarInbox())).Clicked()
	}).AlignSelf(ui.Center)
	if clicked {
		m.inboxOpen = true
	}
}

// inboxDrawer lists every session's waiting actions, with the same buttons
// as the cards in the session: only these buttons answer an approval.
func (m *Model) inboxDrawer(c *ui.Context, tk *theme.Tokens) {
	waiting, _ := waitingSessions(m.sessions)
	feedback.Drawer(c, &m.inboxOpen, feedback.DrawerProps{Title: locales.InboxTitle(), Size: inboxWidth}, func() {
		if len(waiting) == 0 {
			ui.Text(c, locales.InboxEmpty()).TextColor(tk.TextDescription)
			return
		}
		ui.Column(c).Gap(16).Children(func() {
			for _, s := range waiting {
				m.inboxSession(c.Key(sessionKey(s.ID)), tk, s)
			}
		})
	})
}

func (m *Model) inboxSession(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	ui.Column(c).Gap(8).Children(func() {
		title := sessionTitle(s)
		open := ui.ButtonBase(c).Label(locales.InboxOpen(title)).Row().Gap(8).AlignItems(ui.Center).
			Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
		open.Children(func() {
			display.AgentAvatar(c, display.AgentAvatarProps{Seed: s.ID, Name: providerName(s.Provider), Size: 20, State: avatarState(s.Status)})
			ui.Text(c, title).Grow(1).MinWidth(0).FontWeight(600).TextColor(tk.Text).SingleLine()
			ui.Text(c, providerName(s.Provider)).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		})
		if open.Clicked() {
			m.Select(s.ID)
			m.settingsOpen = false
			m.inboxOpen = false
		}
		for _, a := range s.Approvals {
			m.approvalCard(c.Key(approvalKey(a.ID)), tk, s.ID, a)
		}
	})
}

// waitingTag counts a session's waiting actions in its sidebar row.
func waitingTag(c *ui.Context, s agent.Snapshot) {
	if n := len(s.Approvals); n > 0 {
		display.Tag(c, strconv.Itoa(n), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
	}
}
