package view

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

// allWorkflowGraphs returns the single unified catalog of DAG workflows:
// built-in canvas templates, user-saved workflows (workflows.json), and
// repository-tracked workflows (<project>/.agent-desk/workflows/*.json).
func (m *Model) allWorkflowGraphs(projectDir string) []config.WorkflowGraph {
	seen := map[string]bool{}
	var out []config.WorkflowGraph
	add := func(list []config.WorkflowGraph) {
		for _, g := range list {
			if g.ID == "" || seen[g.ID] {
				continue
			}
			seen[g.ID] = true
			out = append(out, g)
		}
	}
	add(m.builtInWorkflowGraphs())
	add(m.savedWorkflowGraphs())
	if strings.TrimSpace(projectDir) != "" {
		add(config.LoadProjectWorkflows(projectDir))
	}
	return out
}

func (m *Model) sessionProjectDir(sessionID string) string {
	if s, ok := m.session(sessionID); ok {
		if p := projectOf(s); p != "" {
			return p
		}
		if s.Cwd != "" {
			return s.Cwd
		}
	}
	if s, ok := m.Selected(); ok {
		if p := projectOf(s); p != "" {
			return p
		}
		if s.Cwd != "" {
			return s.Cwd
		}
	}
	return m.home
}

func (m *Model) workflowGraphByKey(key, projectDir string) (config.WorkflowGraph, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return config.WorkflowGraph{}, false
	}
	for _, g := range m.allWorkflowGraphs(projectDir) {
		if g.ID == key || strings.TrimPrefix(g.ID, "builtin:") == key || strings.EqualFold(g.Name, key) {
			return g, true
		}
	}
	return config.WorkflowGraph{}, false
}

// launchWorkflowFromComposer takes session id's current draft (with any pasted
// blocks expanded), switches to the Workflow Canvas loaded with workflow g
// bound to the session's workspace directory, and immediately starts the DAG run.
func (m *Model) launchWorkflowFromComposer(id string, g config.WorkflowGraph) error {
	draft := m.draft(id)
	task := strings.TrimSpace(m.composeMessageText(id, *draft))
	if task == "" {
		return agent.ErrEmptyMessage
	}
	cwd := m.sessionProjectDir(id)
	*draft = ""
	m.dropPastes(id)

	m.OpenWorkflowCanvas()
	m.loadWorkflowGraph(g)
	if cwd != "" {
		m.wfCanvas.cwd = cwd
	}
	m.wfCanvas.task = task
	m.startWorkflowCanvas()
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
