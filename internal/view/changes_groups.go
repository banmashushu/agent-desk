package view

import (
	"log/slog"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

// The groups of changed files, as git keeps them apart: staged, in the
// index, for the next commit; not staged, untracked files among them; and,
// in an agent's own worktree, committed since the agent started.
const (
	groupAll       = "all"
	groupStaged    = "staged"
	groupUnstaged  = "unstaged"
	groupCommitted = "committed"
)

// indexAction is what a file's index button does.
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
	case groupUnstaged:
		return groupRow{group, indexStage, true}
	case groupCommitted:
		return groupRow{group: group}
	}
	return groupRow{group: group, revert: true}
}

type changeGroup struct {
	id, title string
	files     []gitx.FileChange
	patch     string
}

// changeGroups lists the changed files by group, each under a heading
// with a button that stages or unstages it whole.
func (m *Model) changeGroups(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, ch gitx.Changes) {
	groups := []changeGroup{
		{groupStaged, locales.ChangesStaged(strconv.Itoa(len(ch.Staged))), ch.Staged, ch.StagedPatch},
		{groupUnstaged, locales.ChangesUnstaged(strconv.Itoa(len(ch.Unstaged))), ch.Unstaged, ch.UnstagedPatch},
	}
	if done := committedSinceBase(ch); len(done) > 0 {
		groups = append(groups, changeGroup{groupCommitted, locales.ChangesCommittedSinceBase(strconv.Itoa(len(done))), done, ch.Patch})
	}
	for _, g := range groups {
		if len(g.files) == 0 {
			continue
		}
		m.groupHeading(c.Key(fileKey("group:"+g.id)), tk, s.ID, g)
		row := rowOf(g.id)
		for _, f := range g.files {
			m.fileRow(c.Key(fileKey(g.id+":"+f.Path)), tk, s, f, g.patch, row)
		}
	}
}

func (m *Model) groupHeading(c *ui.Context, tk *theme.Tokens, sessionID string, g changeGroup) {
	ui.Row(c).Gap(4).Padding(4, 0, 0, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, g.title).Grow(1).FontSize(11).FontWeight(600).TextColor(tk.TextDescription)
		paths := make([]string, len(g.files))
		for i, f := range g.files {
			paths[i] = f.Path
		}
		switch g.id {
		case groupStaged:
			m.indexAllButton(c, sessionID, paths, indexUnstage)
		case groupUnstaged:
			m.indexAllButton(c, sessionID, paths, indexStage)
		}
	})
}

// indexButton stages or unstages one file, where git can.
func (m *Model) indexButton(c *ui.Context, sessionID, path string, a indexAction) {
	if _, ok := m.core.(app.Staging); !ok || a == indexNone {
		return
	}
	icon, label := lucide.Plus(), locales.ChangesStageFile(path)
	if a == indexUnstage {
		icon, label = lucide.Minus(), locales.ChangesUnstageFile(path)
	}
	if action.ActionIcon(c, icon, small(label)).Label(label).Clicked() {
		m.changeIndex(sessionID, []string{path}, a)
	}
}

func (m *Model) indexAllButton(c *ui.Context, sessionID string, paths []string, a indexAction) {
	if _, ok := m.core.(app.Staging); !ok {
		return
	}
	icon, label := lucide.Plus(), locales.ChangesStageAll()
	if a == indexUnstage {
		icon, label = lucide.Minus(), locales.ChangesUnstageAll()
	}
	if action.ActionIcon(c, icon, small(label)).Label(label).Clicked() {
		m.changeIndex(sessionID, paths, a)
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

// fileMark is a file's one-letter status: U for one git does not track.
func fileMark(f gitx.FileChange) string {
	if f.Untracked {
		return "U"
	}
	return statusMark(f.Status)
}
