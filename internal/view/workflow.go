package view

import (
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

var errWorkflowRunning = errors.New("a workflow is already running on the canvas")

// allWorkflowGraphs returns the single unified catalog of DAG workflows:
// built-in canvas templates, user-saved workflows (workflows.json), and
// repository-tracked workflows (<project>/.agent-desk/workflows/*.json).
func (m *Model) allWorkflowGraphs(projectDir string) config.WorkflowCatalog {
	var store *config.Workflows
	if h := m.settings.hooks; h != nil {
		store = h.Workflows
	}
	return store.Catalog(projectDir, m.core.Providers())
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
	return m.allWorkflowGraphs(projectDir).Find(key)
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
	if m.hasHeadlessWorkflowEngine() {
		if _, err := m.startWorkflowRun(g, cwd, task, g.Worktree, "composer"); err != nil {
			return err
		}
		m.OpenWorkflowRun(m.wfCanvas.selectedRunID)
		*draft = ""
		m.dropPastes(id)
		return nil
	}
	if m.wfCanvas.running {
		return errWorkflowRunning
	}

	m.OpenWorkflowCanvas()
	m.loadWorkflowGraph(g)
	if cwd != "" {
		m.wfCanvas.cwd = cwd
	}
	m.wfCanvas.task = task
	if err := m.startWorkflowCanvas(); err != nil {
		return err
	}
	*draft = ""
	m.dropPastes(id)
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
