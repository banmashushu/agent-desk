package view

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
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
		if it.row.ID != "" && !isDraftSession(it.row.ID) {
			out = append(out, it.row)
		}
	}
	return out
}

// sidebarItems groups the sidebar's rows by project, each tree under the
// project of the session it started from, projects in the order of their
// latest activity, followed by any saved project environments that have no
// active sessions yet.
func (m *Model) sidebarItems() []sidebarItem {
	rows := m.sidebarRows()
	searching := strings.TrimSpace(m.sidebarQuery) != ""
	compID := ""
	if !searching && m.sidebarFilter == 0 {
		compID = m.companionSessionID()
	}
	var order []string
	groups := map[string][]sessionRow{}
	project := ""
	skipComp := false
	for _, r := range rows {
		if r.depth == 0 {
			skipComp = compID != "" && r.ID == compID
			project = projectOf(r.Snapshot)
		}
		if skipComp {
			continue
		}
		if _, ok := groups[project]; !ok {
			order = append(order, project)
		}
		groups[project] = append(groups[project], r)
	}
	if !searching && m.sidebarFilter == 0 {
		if envs := m.environments(); envs != nil {
			for _, env := range envs.List() {
				if _, ok := groups[env.Path]; !ok {
					order = append(order, env.Path)
					groups[env.Path] = nil
				}
			}
		}
		if m.newSession.open && m.selected == draftSessionID {
			if dp := strings.TrimSpace(m.newSession.cwd); dp != "" {
				clean := filepath.Clean(dp)
				draftRow := sessionRow{Snapshot: m.draftSnapshot()}
				if _, ok := groups[clean]; !ok {
					order = append([]string{clean}, order...)
				}
				groups[clean] = append([]sessionRow{draftRow}, groups[clean]...)
			}
		}
	}
	out := make([]sidebarItem, 0, len(rows)+len(order))
	for _, p := range order {
		if p != "" {
			out = append(out, sidebarItem{project: p})
			if !searching && m.foldedProjects[p] {
				continue
			}
		}
		for _, r := range sortPinnedTrees(groups[p]) {
			out = append(out, sidebarItem{row: r})
		}
	}
	return out
}

// sortPinnedTrees places pinned top-level sessions (together with their child
// subtrees) before unpinned ones while preserving activity order within each.
func sortPinnedTrees(rows []sessionRow) []sessionRow {
	var pinned, rest []sessionRow
	inPinned := false
	for _, r := range rows {
		if r.depth == 0 {
			inPinned = r.Pinned
		}
		if inPinned {
			pinned = append(pinned, r)
		} else {
			rest = append(rest, r)
		}
	}
	if len(pinned) == 0 || len(rest) == 0 {
		return rows
	}
	return append(pinned, rest...)
}

func (it sidebarItem) key() any {
	if it.row.ID == "" {
		return projectKey(it.project)
	}
	return sessionKey(it.row.ID)
}

// projectHeading names a project above its sessions, collapses/expands the
// group on click, and offers environment settings and quick + buttons.
func (m *Model) projectHeading(c *ui.Context, tk *theme.Tokens, project string) {
	name := filepath.Base(project)
	if env, ok := m.environmentFor(project); ok {
		name = env.DisplayName()
	}
	folded := m.foldedProjects[project]
	ui.Row(c).Padding(8, 4, 2, 4).Gap(2).AlignItems(ui.Center).Children(func() {
		toggle := ui.ButtonBase(c).Label(name).Row().Grow(1).MinWidth(0).Gap(4).Padding(2, 4).
			AlignItems(ui.Center).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
		toggle.Children(func() {
			chevron := lucide.ChevronDown()
			if folded {
				chevron = lucide.ChevronRight()
			}
			ui.Icon(c, chevron).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, name).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.TextDescription).SingleLine()
		})
		if toggle.Clicked() {
			m.foldedProjects[project] = !folded
		}
		rulesLabel := locales.RulesOpen(name)
		if action.ActionIcon(c, lucide.FileText(), small(rulesLabel)).Label(rulesLabel).Clicked() {
			m.openProjectRules(project)
		}
		if m.environments() != nil {
			cfgLabel := locales.EnvConfigure(name)
			if action.ActionIcon(c, lucide.SlidersHorizontal(), small(cfgLabel)).Label(cfgLabel).Clicked() {
				m.openEnvironmentFor(project)
			}
		}
		addLabel := locales.SidebarNewInProject(name)
		if action.ActionIcon(c, lucide.Plus(), small(addLabel)).Label(addLabel).Clicked() {
			m.openNewSessionAt(project)
		}
	})
}
