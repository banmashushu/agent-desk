package view

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

// workflow is a template the composer can send: built in, or the user's.
type workflow struct {
	key, name string
	// fill puts the task into the template's text.
	fill func(task string) string
}

// builtInWorkflows have the session's agent hand work on in set ways.
func builtInWorkflows(providers []agent.Provider) []workflow {
	out := []workflow{
		{"plan-build", locales.WorkflowPlanBuild(), locales.WorkflowPlanBuildText},
		{"build-review", locales.WorkflowBuildReview(), locales.WorkflowBuildReviewText},
		{"compare", locales.WorkflowCompare(), locales.WorkflowCompareText},
		{"split", locales.WorkflowSplit(), locales.WorkflowSplitText},
	}
	if slices.Contains(providers, agent.Antigravity) {
		out = append(out,
			workflow{"plan-build-agy", locales.WorkflowPlanBuildAgy(), locales.WorkflowPlanBuildAgyText},
			workflow{"build-review-agy", locales.WorkflowBuildReviewAgy(), locales.WorkflowBuildReviewAgyText},
			workflow{"compare-all", locales.WorkflowCompareAll(), locales.WorkflowCompareAllText},
		)
	}
	return out
}

// workflows are the built-in templates, then the user's.
func (m *Model) workflows() []workflow {
	out := builtInWorkflows(m.core.Providers())
	for i, t := range m.templates() {
		text := t.Text
		out = append(out, workflow{"mine-" + strconv.Itoa(i), t.Name, func(task string) string { return config.Fill(text, task) }})
	}
	return out
}

func (m *Model) templates() []config.Template {
	if h := m.settings.hooks; h != nil && h.Templates != nil {
		return h.Templates.List()
	}
	return nil
}

// workflowMenu sends the composer's task wrapped in a template, so the
// session's agent works through it, handing work on as it says.
func (m *Model) workflowMenu(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	empty := m.draftEmpty(s.ID)
	list := m.workflows()
	items := make([]overlay.MenuItem, len(list))
	for i, w := range list {
		items[i] = overlay.MenuItem{Key: w.key, Label: w.name}
	}
	open := m.workflowOpen[s.ID]
	chosen := overlay.DropdownMenu(c.Key(menuKey{"workflow", s.ID}), &open, overlay.DropdownMenuProps{Items: items}, func(t ui.Element) {
		menuTrigger(c, tk, t, lucide.Workflow(), locales.WorkflowMenu(), empty)
	})
	m.workflowOpen[s.ID] = open
	if chosen == "" || empty {
		return
	}
	for _, w := range list {
		if w.key == chosen {
			m.runWorkflow(s.ID, w)
		}
	}
}

// runWorkflow sends the template, filled with the draft, as the user's
// message; on failure the draft stays as it was.
func (m *Model) runWorkflow(id string, w workflow) {
	if err := m.sendThrough(id, w); err != nil {
		m.sendFailure = sendFailureMessage(err)
	}
}

// sendThrough sends the template of w filled with session id's draft, its
// pastes in their places, as the user's message. On failure the draft and
// its pastes stay as they were.
func (m *Model) sendThrough(id string, w workflow) error {
	draft := m.draft(id)
	typed, pastes := *draft, m.pastedBlocks[id]
	*draft = w.fill(strings.TrimSpace(m.composeMessageText(id, typed)))
	m.dropPastes(id)
	if err := m.sendFrom(id); err != nil {
		*draft = typed
		if len(pastes) > 0 {
			m.pastedBlocks[id] = pastes
		}
		return err
	}
	return nil
}

// menuKey keeps the composer's menus apart from each other.
type menuKey struct{ menu, session string }

// menuTrigger is the look of the composer's small menu buttons.
func menuTrigger(c *ui.Context, tk *theme.Tokens, t ui.Element, icon *ui.SVG, label string, disabled bool) {
	t.Label(label).Row().Gap(4).Padding(0, 8).Height(24).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).
		FontSize(12).TextColor(tk.TextSecondary).Disabled(disabled).Cursor(ui.CursorPointer)
	if t.Hovered() && !disabled {
		t.Background(tk.FillQuaternary)
	}
	if disabled {
		t.Opacity(0.5).Cursor(ui.CursorNotAllowed)
	}
	t.Children(func() {
		ui.Icon(c, icon).FontSize(13)
		ui.Text(c, label)
	})
}
