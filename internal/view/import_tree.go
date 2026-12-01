package view

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// importGroup is the CLI sessions of one project in the import list.
type importGroup struct {
	path  string // the project's folder
	name  string // its environment's name, or the folder's
	items []agent.ExternalSession
}

func importID(ext agent.ExternalSession) string {
	return string(ext.Provider) + ":" + ext.ProviderID
}

func importTitle(ext agent.ExternalSession) string {
	if ext.Title != "" {
		return ext.Title
	}
	return filepath.Base(ext.Cwd)
}

// importGroups puts items, newest first, under their projects, the project
// with the newest session first.
func (m *Model) importGroups(items []agent.ExternalSession) []importGroup {
	var out []importGroup
	at := map[string]int{}
	for _, ext := range items {
		path, name := m.importProject(ext.Cwd)
		i, ok := at[path]
		if !ok {
			i = len(out)
			at[path] = i
			out = append(out, importGroup{path: path, name: name})
		}
		out[i].items = append(out[i].items, ext)
	}
	return out
}

// importProject is the project a session in folder cwd belongs to: the
// environment whose folder holds it, the deepest if several do, or else
// the folder itself.
func (m *Model) importProject(cwd string) (path, name string) {
	clean := filepath.Clean(cwd)
	path, name = clean, filepath.Base(clean)
	envs := m.environments()
	if envs == nil {
		return path, name
	}
	best := ""
	for _, env := range envs.List() {
		p := filepath.Clean(env.Path)
		prefix := p
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator) // the root ends in one already
		}
		inside := clean == p || strings.HasPrefix(clean, prefix)
		if inside && len(p) > len(best) {
			best, path, name = p, p, env.DisplayName()
		}
	}
	return path, name
}

// importGroupView draws a project's heading, with a box that ticks all its
// sessions, and its sessions unless it is folded.
func (m *Model) importGroupView(c *ui.Context, tk *theme.Tokens, g importGroup) {
	folded := m.importDlg.folded[g.path]
	ui.Row(c).Gap(6).Padding(6, 4, 2, 4).AlignItems(ui.Center).Children(func() {
		m.pickBox(c, locales.ImportPick(g.name), g.items)
		toggle := ui.ButtonBase(c).Label(g.name+" ("+g.path+")").Row().Grow(1).MinWidth(0).Gap(6).
			Padding(2, 4).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if toggle.Hovered() {
			toggle.Background(tk.FillQuaternary)
		}
		toggle.Children(func() {
			chevron := lucide.ChevronDown()
			if folded {
				chevron = lucide.ChevronRight()
			}
			ui.Icon(c, chevron).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, g.name).FontSize(tk.FontSizeSM).FontWeight(600).TextColor(tk.Text).Shrink(0)
			ui.Text(c, g.path).Grow(1).MinWidth(0).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
			ui.Text(c, strconv.Itoa(len(g.items))).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
		})
		if toggle.Clicked() {
			m.toggleImportFold(g.path)
		}
	})
	if folded {
		return
	}
	for _, ext := range g.items {
		m.importRow(c.Key(importKey(importID(ext))), tk, ext, g.path)
	}
}

func (m *Model) toggleImportFold(path string) {
	if m.importDlg.folded == nil {
		m.importDlg.folded = map[string]bool{}
	}
	m.importDlg.folded[path] = !m.importDlg.folded[path]
}

// importRow is one CLI session: a box that ticks it, what it is, and a
// button that imports it alone and opens it. Clicking the row ticks it.
func (m *Model) importRow(c *ui.Context, tk *theme.Tokens, ext agent.ExternalSession, project string) {
	title := importTitle(ext)
	ui.Row(c).Padding(4, 8, 4, 24).Gap(8).AlignItems(ui.Center).Radius(tk.BorderRadius).Children(func() {
		m.pickBox(c, locales.ImportPick(title), []agent.ExternalSession{ext})
		body := ui.ButtonBase(c).Label(title).Row().Grow(1).MinWidth(0).Gap(8).Padding(4, 6).
			Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if body.Hovered() {
			body.Background(tk.FillQuaternary)
		}
		body.Children(func() {
			display.Tag(c, providerName(ext.Provider), display.TagProps{Size: theme.Small}).Shrink(0)
			ui.Text(c, title).Grow(1).MinWidth(0).FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine()
			// A session in a folder below its project's says which.
			if rel, err := filepath.Rel(project, filepath.Clean(ext.Cwd)); err == nil && rel != "." {
				ui.Text(c, rel).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Shrink(0).SingleLine()
			}
		})
		if body.Clicked() && !m.importDlg.batch.running {
			m.setPicked([]agent.ExternalSession{ext}, !m.importDlg.picked[importID(ext)])
		}
		open := locales.ImportOpen() + " " + title
		busy := m.importDlg.batch.running || m.importDlg.loading
		if action.ActionIcon(c, lucide.ArrowDownToLine(), small(locales.ImportOpen())).Label(open).
			Disabled(busy).Clicked() && !busy {
			m.importExternal(ext, title)
		}
	})
}

// pickBox draws a box that ticks items, shown mixed when only some are.
func (m *Model) pickBox(c *ui.Context, label string, items []agent.ExternalSession) {
	all, some := m.pickedState(items)
	checked := all
	choice.Checkbox(c, &checked, "", choice.CheckboxProps{Indeterminate: some && !all}).
		Label(label).Shrink(0).Disabled(m.importDlg.batch.running)
	if checked != all && !m.importDlg.batch.running {
		m.setPicked(items, checked)
	}
}
