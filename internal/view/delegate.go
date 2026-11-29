package view

import (
	"errors"
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// bothAgents is the menu's key for handing a task to every agent.
const bothAgents = "both"

// delegateMenu hands the composer's text to another agent, or to each of
// them side by side, as children of this session: their results come back
// to it.
func (m *Model) delegateMenu(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	providers := m.core.Providers()
	empty := strings.TrimSpace(*m.draft(s.ID)) == ""
	if len(providers) == 0 {
		return
	}
	items := make([]overlay.MenuItem, 0, len(providers)+1)
	for _, p := range providers {
		items = append(items, overlay.MenuItem{Key: string(p), Label: locales.DelegateTo(providerName(p))})
	}
	if len(providers) > 1 {
		items = append(items, overlay.MenuItem{Key: bothAgents, Label: locales.DelegateBoth()})
	}
	busy := m.delegating[s.ID]
	open := m.delegateOpen[s.ID]
	chosen := overlay.DropdownMenu(c.Key(sessionKey(s.ID)), &open, overlay.DropdownMenuProps{Items: items}, func(t ui.Element) {
		t.Label(locales.Delegate()).Row().Gap(4).Padding(0, 8).Height(24).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).
			FontSize(12).TextColor(tk.TextSecondary).Disabled(empty || busy).Cursor(ui.CursorPointer)
		if t.Hovered() && !empty {
			t.Background(tk.FillQuaternary)
		}
		if empty || busy {
			t.Opacity(0.5).Cursor(ui.CursorNotAllowed)
		}
		t.Children(func() {
			ui.Icon(c, lucide.GitFork()).FontSize(13)
			ui.Text(c, locales.Delegate())
		})
	})
	m.delegateOpen[s.ID] = open
	switch {
	case chosen == "" || empty || busy:
	case chosen == bothAgents:
		m.delegate(s, providers)
	default:
		m.delegate(s, []agent.Provider{agent.Provider(chosen)})
	}
}

// delegate hands the session's draft on off the main thread, as cutting
// the children's worktrees takes a while. The draft clears at once, so
// nothing sends it again meanwhile, and comes back if the task went
// nowhere and nothing new was typed.
func (m *Model) delegate(s agent.Snapshot, providers []agent.Provider) {
	draft := m.draft(s.ID)
	task := strings.TrimSpace(*draft)
	*draft = ""
	if m.post == nil {
		went, err := m.core.Delegate(s.ID, providers, task)
		m.delegated(s.ID, task, went, err)
		return
	}
	m.delegating[s.ID] = true
	core, post := m.core, m.post
	m.background(func() {
		went, err := core.Delegate(s.ID, providers, task)
		post(func() { m.delegated(s.ID, task, went, err) })
	})
}

func (m *Model) delegated(id, task string, went []agent.Provider, err error) {
	delete(m.delegating, id)
	if len(went) > 0 {
		names := make([]string, len(went))
		for i, p := range went {
			names[i] = providerName(p)
		}
		m.toast(feedback.ToastProps{Title: locales.Delegated(strings.Join(names, " · ")), Type: feedback.ToastSuccess})
		m.Refresh()
	} else if draft := m.draft(id); strings.TrimSpace(*draft) == "" {
		*draft = task
	}
	if err != nil {
		slog.Warn("handing a task on failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.DelegateFailed(), Description: delegateProblem(err), Type: feedback.ToastError})
	}
}

func delegateProblem(err error) string {
	switch {
	case errors.Is(err, app.ErrTooDeep):
		return locales.DelegateTooDeep()
	case errors.Is(err, app.ErrTooMany):
		return locales.DelegateTooMany()
	case errors.Is(err, app.ErrOutOfTime):
		return locales.DelegateOutOfTime()
	}
	return ""
}
