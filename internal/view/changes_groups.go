package view

import (
	"log/slog"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// The groups of changed files, as IntelliJ shows them: staged, for the
// next commit; tracked files changed and not staged; files git does not
// track yet; and, in an agent's own worktree, committed since it started.
const (
	groupAll       = "all"
	groupStaged    = "staged"
	groupUnstaged  = "unstaged"
	groupUntracked = "untracked"
	groupCommitted = "committed"
)

// indexAction is what a file's box does to git's index.
type indexAction int

const (
	indexNone indexAction = iota
	indexStage
	indexUnstage
)

// groupRow is how a file row of a group behaves.
type groupRow struct {
	group  string
	index  indexAction
	revert bool
}

func rowOf(group string) groupRow {
	switch group {
	case groupStaged:
		return groupRow{group, indexUnstage, true}
	case groupUnstaged, groupUntracked:
		return groupRow{group, indexStage, true}
	case groupCommitted:
		return groupRow{group: group}
	}
	return groupRow{group: group, revert: true}
}

type changeGroup struct {
	id    string
	files []gitx.FileChange
	patch string
}

func groupTitle(id string) string {
	switch id {
	case groupStaged:
		return locales.ChangesGroupStaged()
	case groupUntracked:
		return locales.ChangesGroupUntracked()
	case groupCommitted:
		return locales.ChangesGroupCommitted()
	}
	return locales.ChangesGroupChanges()
}

// changeGroups lists the changed files by group, each under a heading that
// folds it and, with its box, stages or unstages it whole.
func (m *Model) changeGroups(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, ch gitx.Changes) {
	var tracked, untracked []gitx.FileChange
	for _, f := range ch.Unstaged {
		if f.Untracked {
			untracked = append(untracked, f)
		} else {
			tracked = append(tracked, f)
		}
	}
	groups := []changeGroup{
		{groupStaged, ch.Staged, ch.StagedPatch},
		{groupUnstaged, tracked, ch.UnstagedPatch},
		{groupUntracked, untracked, ch.UnstagedPatch},
		{groupCommitted, committedSinceBase(ch), ch.Patch},
	}
	for _, g := range groups {
		if len(g.files) == 0 {
			continue
		}
		folded := m.changesFolded[s.ID]["group:"+g.id]
		m.groupHeading(c.Key(fileKey("group:"+g.id)), tk, s.ID, g, folded)
		if !folded {
			m.groupFiles(c, tk, s, g)
		}
	}
}

func (m *Model) groupHeading(c *ui.Context, tk *theme.Tokens, sessionID string, g changeGroup, folded bool) {
	title := groupTitle(g.id)
	ui.Row(c).Gap(6).Padding(4, 4, 0, 0).AlignItems(ui.Center).Children(func() {
		fold := ui.ButtonBase(c).Label(locales.ChangesFoldGroup(title)).Row().Gap(4).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		fold.Children(func() {
			chevron := lucide.ChevronDown()
			if folded {
				chevron = lucide.ChevronRight()
			}
			ui.Icon(c, chevron).FontSize(11).TextColor(tk.TextDescription)
		})
		if fold.Clicked() {
			m.toggleChangesFold(sessionID, "group:"+g.id)
		}
		m.groupBox(c, sessionID, g, title)
		ui.Text(c, title).FontSize(tk.FontSizeSM).FontWeight(600).TextColor(tk.Text).SingleLine()
		ui.Text(c, locales.DiffFileCount(strconv.Itoa(len(g.files)))).FontSize(11).TextColor(tk.TextDescription).SingleLine()
	})
}

// groupBox is the box that stages or unstages a whole group: checked for
// what is staged.
func (m *Model) groupBox(c *ui.Context, sessionID string, g changeGroup, title string) {
	a := rowOf(g.id).index
	if _, ok := m.core.(app.Staging); !ok || a == indexNone {
		return
	}
	checked := a == indexUnstage
	label := locales.ChangesStageGroup(title)
	if checked {
		label = locales.ChangesUnstageGroup(title)
	}
	choice.Checkbox(c, &checked, "", choice.CheckboxProps{Size: 14}).Label(label)
	if checked != (a == indexUnstage) {
		paths := make([]string, len(g.files))
		for i, f := range g.files {
			paths[i] = f.Path
		}
		m.changeIndex(sessionID, paths, a)
	}
}

// groupFiles lists a group's files flat, each with its folder dimmed, or
// as a tree of folders.
func (m *Model) groupFiles(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, g changeGroup) {
	row := rowOf(g.id)
	if !m.changesByFolder {
		for _, f := range g.files {
			m.fileRow(c.Key(fileKey(g.id+":"+f.Path)), tk, s, f, g.patch, row, 1)
		}
		return
	}
	folded := m.changesFolded[s.ID]
	for _, n := range fileTreeRows(g.files, prefixed(folded, g.id+":")) {
		if n.file == nil {
			m.changesFolderRow(c.Key(fileKey(g.id+":dir:"+n.path)), tk, s.ID, g.id, n)
			continue
		}
		m.fileRow(c.Key(fileKey(g.id+":"+n.path)), tk, s, *n.file, g.patch, row, n.depth+1)
	}
}

// prefixed is the folds of one group, by folder.
func prefixed(folded map[string]bool, prefix string) map[string]bool {
	out := map[string]bool{}
	for k, v := range folded {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			out[k[len(prefix):]] = v
		}
	}
	return out
}

func (m *Model) changesFolderRow(c *ui.Context, tk *theme.Tokens, sessionID, group string, n fileNode) {
	row := ui.ButtonBase(c).Label(locales.DiffFolderToggle(n.path)).Row().Gap(4).AlignItems(ui.Center).
		Padding(2, 4, 2, float32(4+(n.depth+1)*diffTreeIndent)).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillQuaternary)
	}
	row.Children(func() {
		chevron, folder := lucide.ChevronDown(), lucide.FolderOpen()
		if n.folded {
			chevron, folder = lucide.ChevronRight(), lucide.Folder()
		}
		ui.Icon(c, chevron).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
		ui.Icon(c, folder).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, n.name).Grow(1).MinWidth(0).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary).SingleLine()
	})
	if row.Clicked() {
		m.toggleChangesFold(sessionID, group+":"+n.path)
	}
}

// toggleChangesFold folds or unfolds a group, or a folder of one.
func (m *Model) toggleChangesFold(sessionID, key string) {
	next := map[string]bool{}
	for k, v := range m.changesFolded[sessionID] {
		next[k] = v
	}
	if next[key] {
		delete(next, key)
	} else {
		next[key] = true
	}
	if m.changesFolded == nil {
		m.changesFolded = map[string]map[string]bool{}
	}
	m.changesFolded[sessionID] = next
}

// byFolderToggle switches the panel between a flat list and folders.
func (m *Model) byFolderToggle(c *ui.Context) {
	icon, label := lucide.ListTree(), locales.ChangesByFolder()
	if m.changesByFolder {
		icon, label = lucide.List(), locales.ChangesFlatList()
	}
	if action.ActionIcon(c, icon, small(label)).Label(label).Clicked() {
		m.changesByFolder = !m.changesByFolder
	}
}

// changeIndex stages or unstages paths off the main thread, as git takes
// a while, and says so when it fails.
func (m *Model) changeIndex(sessionID string, paths []string, a indexAction) {
	st, ok := m.core.(app.Staging)
	if !ok {
		return
	}
	op := st.StageFiles
	if a == indexUnstage {
		op = st.UnstageFiles
	}
	done := func(err error) {
		if err != nil {
			slog.Warn("staging changes failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.ChangesStageFailed(), Type: feedback.ToastError})
		}
	}
	if m.post == nil {
		done(op(sessionID, paths))
		return
	}
	post := m.post
	m.background(func() {
		err := op(sessionID, paths)
		post(func() { done(err) })
	})
}

// committedSinceBase are the files changed since the base that are
// neither staged nor not: committed since, in an agent's own worktree.
func committedSinceBase(ch gitx.Changes) []gitx.FileChange {
	open := map[string]bool{}
	for _, f := range append(ch.Staged, ch.Unstaged...) {
		open[f.Path] = true
	}
	var out []gitx.FileChange
	for _, f := range ch.Files {
		if !open[f.Path] {
			out = append(out, f)
		}
	}
	return out
}
