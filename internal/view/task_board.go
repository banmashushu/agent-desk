package view

import (
	"log/slog"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/tasks"
	"agent-desk/locales"
)

type taskBoardKey string

type taskBoardState struct {
	open      bool
	title     string
	provider  agent.Provider
	worktree  bool
	dependsOn string
	autoStart bool
	starting  map[string]bool
}

// SetTasksStore attaches the persistent Kanban task store.
func (m *Model) SetTasksStore(st *tasks.Store) {
	m.tasksStore = st
}

func (m *Model) taskStore() *tasks.Store {
	if m.tasksStore == nil {
		m.tasksStore = tasks.NewMemoryStore()
	}
	return m.tasksStore
}

// OpenTaskBoard opens the 4-column Agent Task Board page.
func (m *Model) OpenTaskBoard() {
	m.showSession()
	m.taskBoard.open = true
	if m.taskBoard.provider == "" {
		if ps := m.core.Providers(); len(ps) > 0 {
			m.taskBoard.provider = ps[0]
		} else {
			m.taskBoard.provider = agent.Claude
		}
	}
	if !m.taskBoard.worktree {
		m.taskBoard.worktree = true
	}
}

func (m *Model) taskBoardPage(c *ui.Context, tk *theme.Tokens) {
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	all := m.taskStore().List()
	providers := m.core.Providers()

	ui.Box(c).Grow(1).Basis(0).MinWidth(0).Padding(0, 8, 8, 0).Children(func() {
		ui.Column(c).Fill().Radius(tk.BorderRadiusLG).Background(tk.BgContainer).
			Border(1, edge).Clip().Children(func() {
			// Header.
			ui.Row(c).Shrink(0).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, lucide.Kanban()).FontSize(16).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, locales.TasksBoardTitle()).Grow(1).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text).SingleLine()
				if action.ActionIcon(c.Key(taskBoardKey("close")), lucide.X(), small(locales.NewSessionCancel())).Clicked() {
					m.taskBoard.open = false
				}
			})
			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			// Quick-add bar with optional dependency selector & Auto-start toggle.
			ui.Row(c).Shrink(0).Padding(10, 16).Gap(8).Wrap().AlignItems(ui.Center).Background(tk.FillQuaternary).Children(func() {
				ui.Box(c).Grow(1).MinWidth(220).Children(func() {
					field.Input(c.Key(taskBoardKey("add-title")), &m.taskBoard.title, field.InputProps{
						Size:        theme.Small,
						Placeholder: locales.TasksAddPlaceholder(),
					}).Label(locales.TasksAddPlaceholder())
				})
				// Provider cycle pill.
				pBtn := ui.ButtonBase(c.Key(taskBoardKey("add-prov"))).Label(providerName(m.taskBoard.provider)).
					Row().Height(26).Padding(0, 8).Gap(4).AlignItems(ui.Center).
					Radius(tk.BorderRadiusSM).Background(tk.BgContainer).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer).Shrink(0)
				pBtn.Children(func() {
					ui.Text(c, providerName(m.taskBoard.provider)).FontSize(12).TextColor(tk.Text).SingleLine()
					if len(providers) > 1 {
						ui.Icon(c, lucide.ChevronDown()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
					}
				})
				if pBtn.Clicked() && len(providers) > 1 {
					idx := 0
					for i, p := range providers {
						if p == m.taskBoard.provider {
							idx = i
							break
						}
					}
					m.taskBoard.provider = providers[(idx+1)%len(providers)]
				}
				// Optional dependency picker (cycles through non-done tasks).
				depLabel := locales.TasksNoDependency()
				if m.taskBoard.dependsOn != "" {
					if dep, ok := m.taskStore().ByID(m.taskBoard.dependsOn); ok {
						depLabel = locales.TasksDependsOn(firstLine(dep.Title))
					} else {
						m.taskBoard.dependsOn = ""
					}
				}
				depBtn := ui.ButtonBase(c.Key(taskBoardKey("add-dep"))).Label(depLabel).
					Row().Height(26).Padding(0, 8).Gap(4).AlignItems(ui.Center).
					Radius(tk.BorderRadiusSM).Background(tk.BgContainer).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer).Shrink(0)
				depBtn.Children(func() {
					ui.Icon(c, lucide.Link()).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
					ui.Text(c, depLabel).FontSize(11).TextColor(tk.TextSecondary).SingleLine().MaxWidth(160)
				})
				if depBtn.Clicked() {
					var candidates []string
					candidates = append(candidates, "")
					for _, t := range all {
						if t.Status != tasks.StatusDone {
							candidates = append(candidates, t.ID)
						}
					}
					cur := 0
					for i, id := range candidates {
						if id == m.taskBoard.dependsOn {
							cur = i
							break
						}
					}
					m.taskBoard.dependsOn = candidates[(cur+1)%len(candidates)]
				}
				if m.taskBoard.dependsOn != "" {
					choice.Checkbox(c.Key(taskBoardKey("add-auto")), &m.taskBoard.autoStart, locales.TasksAutoStart(), choice.CheckboxProps{})
				}
				choice.Checkbox(c.Key(taskBoardKey("add-wt")), &m.taskBoard.worktree, locales.ArenaIsolateWorktree(), choice.CheckboxProps{})
				if action.Button(c.Key(taskBoardKey("add-btn")), locales.TasksAddButton(), action.ButtonProps{
					Size: theme.Small, Variant: action.Primary,
				}).Disabled(strings.TrimSpace(m.taskBoard.title) == "").Shrink(0).Clicked() {
					m.addBoardTask()
				}
			})
			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			// 4-column Kanban board.
			cols := []struct {
				status tasks.Status
				title  string
				color  display.TagColor
			}{
				{tasks.StatusTodo, locales.TasksColTodo(), ""},
				{tasks.StatusInProgress, locales.TasksColInProgress(), display.TagProcessing},
				{tasks.StatusReview, locales.TasksColReview(), display.TagWarning},
				{tasks.StatusDone, locales.TasksColDone(), display.TagSuccess},
			}
			ui.Row(c).Grow(1).Basis(0).MinHeight(0).Padding(12).Gap(10).AlignItems(ui.Stretch).Children(func() {
				for _, col := range cols {
					var items []tasks.Task
					for _, t := range all {
						if t.Status == col.status {
							items = append(items, t)
						}
					}
					ui.Column(c.Key(taskBoardKey("col:"+string(col.status)))).Grow(1).Basis(0).MinWidth(0).
						Padding(8).Gap(8).Radius(tk.BorderRadius).Background(tk.FillQuaternary).
						Border(1, tk.BorderSecondary).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							display.Tag(c, col.title, display.TagProps{Size: theme.Small, Color: col.color})
							ui.Text(c, strconv.Itoa(len(items))).FontSize(11).TextColor(tk.TextTertiary)
						})
						ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(8).Children(func() {
							for _, item := range items {
								m.taskBoardCard(c.Key(taskBoardKey("card:"+item.ID)), tk, item)
							}
						})
					})
				}
			})
		})
	})
}

func (m *Model) taskBoardCard(c *ui.Context, tk *theme.Tokens, t tasks.Task) {
	blocked := m.taskStore().BlockedCount(t)
	ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(tk.BorderRadius).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Start).Children(func() {
			ui.Text(c, t.Title).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.Text)
			if action.ActionIcon(c.Key(taskBoardKey("del:"+t.ID)), lucide.Trash2(), small(locales.SquadsDelete())).Clicked() {
				_ = m.taskStore().Delete(t.ID)
			}
		})
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			if t.Provider != "" {
				display.Tag(c, providerName(t.Provider), display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if blocked > 0 {
				display.Tag(c, locales.TasksBlockedBy(strconv.Itoa(blocked)), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
			}
		})
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			if t.SessionID != "" {
				if action.Button(c.Key(taskBoardKey("open:"+t.ID)), locales.TasksOpenSession(), action.ButtonProps{
					Size: theme.Small, Variant: action.Text,
				}).Clicked() {
					m.taskBoard.open = false
					m.OpenSession(t.SessionID)
				}
			}
			if t.Status == tasks.StatusTodo {
				if action.Button(c.Key(taskBoardKey("start:"+t.ID)), locales.TasksStart(), action.ButtonProps{
					Size: theme.Small, Variant: action.Primary,
				}).Label(locales.TasksStart()+" "+t.Title).Disabled(blocked > 0 || m.taskBoard.starting[t.ID]).Clicked() {
					m.startBoardTask(t)
				}
			}
			if t.Status == tasks.StatusInProgress {
				if action.Button(c.Key(taskBoardKey("rev:"+t.ID)), locales.TasksMarkReview(), action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.TasksMarkReview()+" "+t.Title).Clicked() {
					_, _ = m.taskStore().SetStatus(t.ID, tasks.StatusReview)
				}
			}
			if t.Status != tasks.StatusDone {
				if action.Button(c.Key(taskBoardKey("done:"+t.ID)), locales.TasksMarkDone(), action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.TasksMarkDone()+" "+t.Title).Clicked() {
					m.completeBoardTask(t.ID)
				}
			}
		})
	})
}

func (m *Model) addBoardTask() {
	title := strings.TrimSpace(m.taskBoard.title)
	if title == "" {
		return
	}
	cwd := m.lastCwd
	if s, ok := m.Selected(); ok && projectOf(s) != "" {
		cwd = projectOf(s)
	}
	if cwd == "" {
		cwd = m.home
	}
	var deps []string
	if m.taskBoard.dependsOn != "" {
		deps = []string{m.taskBoard.dependsOn}
	}
	_, _ = m.taskStore().Save(tasks.Task{
		Title:      title,
		ProjectDir: cwd,
		Provider:   m.taskBoard.provider,
		Worktree:   m.taskBoard.worktree,
		Status:     tasks.StatusTodo,
		DependsOn:  deps,
		AutoStart:  m.taskBoard.autoStart && len(deps) > 0,
	})
	m.taskBoard.title = ""
	m.taskBoard.dependsOn = ""
	m.taskBoard.autoStart = false
}

func (m *Model) startBoardTask(t tasks.Task) {
	if m.taskBoard.starting[t.ID] {
		return
	}
	if m.taskBoard.starting == nil {
		m.taskBoard.starting = map[string]bool{}
	}
	m.taskBoard.starting[t.ID] = true

	prov := t.Provider
	if prov == "" {
		if ps := m.core.Providers(); len(ps) > 0 {
			prov = ps[0]
		} else {
			prov = agent.Claude
		}
	}
	cwd := t.ProjectDir
	if cwd == "" {
		cwd = m.home
	}
	extraEnv, setupScript := m.projectAndAccountEnv(cwd, prov)
	run := func() (string, error) {
		id, err := m.core.NewSession(app.NewSessionRequest{
			Provider:    prov,
			Cwd:         cwd,
			Permission:  m.defaultPermissionIn(prov, cwd),
			Worktree:    t.Worktree,
			Env:         extraEnv,
			SetupScript: setupScript,
		})
		if err != nil {
			return "", err
		}
		_ = m.core.Rename(id, t.Title)
		prompt := t.Title
		if strings.TrimSpace(t.Description) != "" {
			prompt += "\n\n" + t.Description
		}
		if err := m.core.Send(id, prompt); err != nil {
			slog.Warn("board task send failed", "task", t.ID, "error", err)
		}
		return id, nil
	}
	finish := func(id string, err error) {
		delete(m.taskBoard.starting, t.ID)
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		cur, stillExists := m.taskStore().ByID(t.ID)
		if !stillExists {
			return
		}
		cur.SessionID = id
		cur.Status = tasks.StatusInProgress
		_, _ = m.taskStore().Save(cur)
		m.Refresh()
		m.toast(feedback.ToastProps{Title: locales.TasksStartedToast(cur.Title), Type: feedback.ToastSuccess})
	}
	if m.post == nil {
		id, err := run()
		finish(id, err)
		return
	}
	post := m.post
	m.background(func() {
		id, err := run()
		post(func() { finish(id, err) })
	})
}

func (m *Model) completeBoardTask(id string) {
	unblocked, err := m.taskStore().SetStatus(id, tasks.StatusDone)
	if err != nil {
		return
	}
	if len(unblocked) > 0 {
		for _, next := range unblocked {
			m.startBoardTask(next)
		}
		m.toast(feedback.ToastProps{
			Title: locales.TasksUnblockedToast(strconv.Itoa(len(unblocked))),
			Type:  feedback.ToastSuccess,
		})
	}
}
