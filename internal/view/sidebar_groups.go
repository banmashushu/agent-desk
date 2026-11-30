package view

import (
	"path/filepath"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
)

// projectKey keys a project's heading in the sidebar.
type projectKey string

// sidebarItem is a row of the sidebar: a project's heading, or a session.
type sidebarItem struct {
	project string
	row     sessionRow
}

// projectOf is the project a session works on: the repository its own
// worktree was cut from, or its folder. Headings show its last element.
func projectOf(s agent.Snapshot) string {
	if s.Repo != "" {
		return filepath.Clean(s.Repo)
	}
	return filepath.Clean(s.Cwd)
}

// shownRows are the sidebar's sessions in the order it shows them.
func (m *Model) shownRows() []sessionRow {
	var out []sessionRow
	for _, it := range m.sidebarItems() {
		if it.row.ID != "" {
			out = append(out, it.row)
		}
	}
	return out
}

// sidebarItems groups the sidebar's rows by project, each tree under the
// project of the session it started from, projects in the order of their
// latest activity. With one project there are no headings.
func (m *Model) sidebarItems() []sidebarItem {
	rows := m.sidebarRows()
	var order []string
	groups := map[string][]sessionRow{}
	project := ""
	for _, r := range rows {
		if r.depth == 0 {
			project = projectOf(r.Snapshot)
		}
		if _, ok := groups[project]; !ok {
			order = append(order, project)
		}
		groups[project] = append(groups[project], r)
	}
	out := make([]sidebarItem, 0, len(rows)+len(order))
	for _, p := range order {
		if len(order) > 1 {
			out = append(out, sidebarItem{project: p})
		}
		for _, r := range groups[p] {
			out = append(out, sidebarItem{row: r})
		}
	}
	return out
}

func (it sidebarItem) key() any {
	if it.row.ID == "" {
		return projectKey(it.project)
	}
	return sessionKey(it.row.ID)
}

// projectHeading names a project above its sessions.
func projectHeading(c *ui.Context, tk *theme.Tokens, project string) {
	ui.Text(c, filepath.Base(project)).Padding(10, 8, 2, 8).FontSize(12).FontWeight(600).TextColor(tk.TextDescription).SingleLine()
}
