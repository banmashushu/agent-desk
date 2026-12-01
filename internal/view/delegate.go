package view

import (
	"errors"
	"log/slog"
	"slices"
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
	empty := m.draftEmpty(s.ID)
	if len(providers) == 0 {
		return
	}
	items := make([]overlay.MenuItem, 0, len(providers)+1)
	for _, p := range providers {
		items = append(items, overlay.MenuItem{Key: string(p), Label: locales.DelegateTo(providerName(p))})
	}
	if len(providers) > 1 {
		label := locales.DelegateBoth()
		if len(providers) > 2 {
			label = locales.DelegateAll()
		}
		items = append(items, overlay.MenuItem{Key: bothAgents, Label: label})
	}
	busy := m.delegating[s.ID]
	open := m.delegateOpen[s.ID]
	chosen := overlay.DropdownMenu(c.Key(menuKey{"delegate", s.ID}), &open, overlay.DropdownMenuProps{Items: items}, func(t ui.Element) {
		menuTrigger(c, tk, t, lucide.GitFork(), locales.Delegate(), empty || busy)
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
// the children's worktrees takes a while; files attached to it go along,
// listed in the task, for the agents to read. The draft clears at once, so
// nothing sends it again meanwhile, and comes back if the task went
// nowhere and nothing new was typed.
func (m *Model) delegate(s agent.Snapshot, providers []agent.Provider) {
	m.delegateFrom(s, providers, composerTarget{})
}

// handedDraft is the message a hand-off took from the composer: its text,
// its pastes, its files and its tags, to give back as they were if no
// agent took it, and the message they made.
type handedDraft struct {
	text    string
	pastes  []pastedBlock
	files   []string
	tags    composerTarget
	message string
}

// delegateFrom hands the draft on, as delegate does, noting the tags that
// sent it.
func (m *Model) delegateFrom(s agent.Snapshot, providers []agent.Provider, tags composerTarget) {
	draft := m.draft(s.ID)
	sent := handedDraft{
		text: *draft, pastes: m.pastedBlocks[s.ID], files: m.attached[s.ID], tags: tags,
		message: strings.TrimSpace(m.composeMessageText(s.ID, *draft)),
	}
	task := agent.WithFiles(sent.message, sent.files)
	*draft = ""
	delete(m.attached, s.ID)
	m.dropPastes(s.ID)
	if m.post == nil {
		went, err := m.core.Delegate(s.ID, providers, task)
		m.delegated(s.ID, sent, went, err)
		return
	}
	m.delegating[s.ID] = true
	core, post := m.core, m.post
	m.background(func() {
		went, err := core.Delegate(s.ID, providers, task)
		post(func() { m.delegated(s.ID, sent, went, err) })
	})
}

func (m *Model) delegated(id string, sent handedDraft, went []agent.Provider, err error) {
	delete(m.delegating, id)
	if len(went) > 0 {
		names := make([]string, len(went))
		for i, p := range went {
			names[i] = providerName(p)
		}
		m.toast(feedback.ToastProps{Title: locales.Delegated(strings.Join(names, " · ")), Type: feedback.ToastSuccess})
		m.Refresh()
		if err != nil {
			slog.Warn("handing a task on failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.DelegateFailed(), Description: delegateProblem(err), Type: feedback.ToastError})
		}
		return
	}
	restored := m.giveBack(id, sent)
	if err != nil {
		slog.Warn("handing a task on failed", "error", err)
	}
	if err == nil && restored {
		return
	}
	desc := delegateProblem(err)
	if !restored {
		// The composer holds something new: say what did not go, as its
		// text cannot come back there.
		preview, _, _ := userMessagePreview(sent.message)
		desc = strings.TrimSpace(desc + "\n" + preview)
	}
	m.toast(feedback.ToastProps{Title: locales.DelegateFailed(), Description: desc, Type: feedback.ToastError})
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

// giveBack puts a message no agent took back in the composer as it was:
// its text, its pastes, its files and its tags together, and only while
// the composer is still empty. Once the user has typed, pasted, attached
// or tagged something
// new, that is a new message: the old files and recipients stay off it,
// or the next send would take it to the agent the old one was for. It
// reports whether the message came back.
func (m *Model) giveBack(id string, sent handedDraft) bool {
	draft := m.draft(id)
	_, tagged := m.composerTargets[id]
	if !m.draftEmpty(id) || len(m.attached[id]) > 0 || tagged {
		return false
	}
	*draft = sent.text
	if len(sent.pastes) > 0 {
		m.pastedBlocks[id] = slices.Clone(sent.pastes)
	}
	if len(sent.files) > 0 {
		m.attached[id] = slices.Clone(sent.files)
	}
	m.setTarget(id, sent.tags)
	return true
}
