package view

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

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
	"agent-desk/internal/config"
	"agent-desk/internal/tasks"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

type taskBoardKey string

type taskBoardState struct {
	open            bool
	title           string
	provider        agent.Provider
	workflowID      string
	worktree        bool
	dependsOn       string
	autoStart       bool
	starting        map[string]bool
	projectFilter   string
	confirmDeleteID string
	addInput        ui.Handle

	detailOpen    bool
	detailDraft   tasks.Task
	detailPicking bool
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
	m.taskBoard.confirmDeleteID = ""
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

func (m *Model) taskBoardProjects(all []tasks.Task) []string {
	seen := map[string]bool{}
	var dirs []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || dir == "." || seen[dir] {
			return
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}
	for _, t := range all {
		add(t.ProjectDir)
	}
	for _, s := range m.sessions {
		add(projectOf(s))
	}
	if m.taskBoard.projectFilter != "" {
		add(m.taskBoard.projectFilter)
	}
	sort.Slice(dirs, func(i, j int) bool {
		ni := strings.ToLower(m.projectDisplayName(dirs[i]))
		nj := strings.ToLower(m.projectDisplayName(dirs[j]))
		if ni != nj {
			return ni < nj
		}
		return dirs[i] < dirs[j]
	})
	return dirs
}

func (m *Model) taskSessionSnapshot(sessionID string) (agent.Snapshot, bool) {
	if sessionID == "" {
		return agent.Snapshot{}, false
	}
	for _, s := range m.sessions {
		if s.ID == sessionID {
			return s, true
		}
	}
	return agent.Snapshot{}, false
}

func (m *Model) taskBoardPage(c *ui.Context, tk *theme.Tokens) {
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	all := m.taskStore().List()
	providers := m.core.Providers()
	projects := m.taskBoardProjects(all)

	// Keyboard shortcuts when Task Board is active and no modal/drawer/text input owns focus.
	if !m.taskBoard.detailOpen && !m.newSession.open && !m.inboxOpen && !m.palette.open && !c.FocusTakesText() {
		if c.Shortcut(0, ui.KeyN) {
			m.taskBoard.addInput.Focus(c)
		}
		if c.Shortcut(0, ui.KeyEscape) && m.taskBoard.confirmDeleteID != "" {
			m.taskBoard.confirmDeleteID = ""
		}
	}

	var visible []tasks.Task
	for _, t := range all {
		if m.taskBoard.projectFilter != "" && strings.TrimSpace(t.ProjectDir) != m.taskBoard.projectFilter {
			continue
		}
		visible = append(visible, t)
	}

	ui.Box(c).Grow(1).Basis(0).MinWidth(0).Padding(0, 8, 8, 0).Children(func() {
		ui.Column(c).Fill().Radius(tk.BorderRadiusLG).Background(tk.BgContainer).
			Border(1, edge).Clip().Children(func() {
			// Header.
			ui.Row(c).Shrink(0).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, lucide.Kanban()).FontSize(16).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, locales.TasksBoardTitle()).Grow(1).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text).SingleLine()
				if _, ok := m.Selected(); ok {
					if action.Button(c.Key(taskBoardKey("gh-import")), locales.TasksImportGitHub(), action.ButtonProps{
						Size: theme.Small,
					}).Shrink(0).Clicked() {
						m.OpenGitHub()
						m.github.tab = 0
					}
				}
				if action.ActionIcon(c.Key(taskBoardKey("close")), lucide.X(), small(locales.NewSessionCancel())).Clicked() {
					m.taskBoard.open = false
					m.taskBoard.detailOpen = false
					m.taskBoard.confirmDeleteID = ""
				}
			})
			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			// Project Filter Bar.
			if len(projects) > 0 {
				ui.Row(c).Shrink(0).Padding(8, 16).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					ui.Icon(c, lucide.Folder()).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
					allVar := action.Default
					if m.taskBoard.projectFilter == "" {
						allVar = action.Primary
					}
					if action.Button(c.Key(taskBoardKey("proj:all")), locales.TasksFilterAll(), action.ButtonProps{
						Size: theme.Small, Variant: allVar,
					}).Label("Project: " + locales.TasksFilterAll()).Shrink(0).Clicked() {
						m.taskBoard.projectFilter = ""
					}
					for _, dir := range projects {
						d := dir
						pVar := action.Default
						if m.taskBoard.projectFilter == d {
							pVar = action.Primary
						}
						name := m.projectDisplayName(d)
						if action.Button(c.Key(taskBoardKey("proj:"+d)), name, action.ButtonProps{
							Size: theme.Small, Variant: pVar,
						}).Label("Project: " + name).Shrink(0).Clicked() {
							m.taskBoard.projectFilter = d
						}
					}
				})
				ui.Box(c).Height(1).Background(tk.BorderSecondary)
			}

			// Quick-add bar with Enter-to-add, dependency selector & Auto-start toggle.
			ui.Row(c).Shrink(0).Padding(10, 16).Gap(8).Wrap().AlignItems(ui.Center).Background(tk.FillQuaternary).Children(func() {
				ui.Box(c).Grow(1).MinWidth(220).Children(func() {
					addIn := field.Input(c.Key(taskBoardKey("add-title")), &m.taskBoard.title, field.InputProps{
						Size:        theme.Small,
						Placeholder: locales.TasksAddPlaceholder(),
					}).Bind(&m.taskBoard.addInput).Label(locales.TasksAddPlaceholder())
					if addIn.Submitted() && strings.TrimSpace(m.taskBoard.title) != "" {
						m.addBoardTask()
					}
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
				// Optional workflow template selector (cycles single agent vs workflow templates).
				if graphs := m.allWorkflowGraphs(m.taskBoard.projectFilter); len(graphs) > 0 {
					wfLabel := locales.TasksModeSingleAgent()
					if m.taskBoard.workflowID != "" {
						for _, g := range graphs {
							if g.ID == m.taskBoard.workflowID {
								wfLabel = g.Name
								break
							}
						}
					}
					wfBtn := ui.ButtonBase(c.Key(taskBoardKey("add-wf"))).Label(wfLabel).
						Row().Height(26).Padding(0, 8).Gap(4).AlignItems(ui.Center).
						Radius(tk.BorderRadiusSM).Background(tk.BgContainer).Border(1, tk.BorderSecondary).Cursor(ui.CursorPointer).Shrink(0)
					wfBtn.Children(func() {
						ui.Icon(c, lucide.Workflow()).FontSize(11).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, wfLabel).FontSize(11).TextColor(tk.TextSecondary).SingleLine().MaxWidth(140)
					})
					if wfBtn.Clicked() {
						cands := make([]string, 0, len(graphs)+1)
						cands = append(cands, "")
						for _, g := range graphs {
							cands = append(cands, g.ID)
						}
						cur := 0
						for i, id := range cands {
							if id == m.taskBoard.workflowID {
								cur = i
								break
							}
						}
						m.taskBoard.workflowID = cands[(cur+1)%len(cands)]
					}
				}
				choice.Checkbox(c.Key(taskBoardKey("add-wt")), &m.taskBoard.worktree, locales.TasksIsolateWorktree(), choice.CheckboxProps{})
				if action.Button(c.Key(taskBoardKey("add-btn")), locales.TasksAddButton(), action.ButtonProps{
					Size: theme.Small, Variant: action.Primary,
				}).Disabled(strings.TrimSpace(m.taskBoard.title) == "").Shrink(0).Clicked() {
					m.addBoardTask()
				}
			})
			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			// 4-column Kanban board.
			cols := taskBoardColumns()
			ui.Row(c).Grow(1).Basis(0).MinHeight(0).Padding(12).Gap(10).AlignItems(ui.Stretch).Children(func() {
				for _, col := range cols {
					var items []tasks.Task
					for _, t := range visible {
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

	m.taskDetailDrawer(c, tk, all)
}

type taskBoardColumn struct {
	status tasks.Status
	title  string
	color  display.TagColor
}

func taskBoardColumns() []taskBoardColumn {
	return []taskBoardColumn{
		{tasks.StatusTodo, locales.TasksColTodo(), ""},
		{tasks.StatusInProgress, locales.TasksColInProgress(), display.TagProcessing},
		{tasks.StatusReview, locales.TasksColReview(), display.TagWarning},
		{tasks.StatusDone, locales.TasksColDone(), display.TagSuccess},
	}
}

func (m *Model) taskBoardCard(c *ui.Context, tk *theme.Tokens, t tasks.Task) {
	blocked := m.taskStore().BlockedCount(t)
	confirmingDel := m.taskBoard.confirmDeleteID == t.ID

	ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(tk.BorderRadius).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Start).Children(func() {
			titleBtn := ui.ButtonBase(c.Key(taskBoardKey("open-detail:" + t.ID))).Label("Details " + t.Title).
				Row().Grow(1).MinWidth(0).Cursor(ui.CursorPointer)
			titleBtn.Children(func() {
				ui.Text(c, t.Title).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.Text)
			})
			if titleBtn.Clicked() {
				m.openTaskDetail(t)
			}
			if action.ActionIcon(c.Key(taskBoardKey("edit:"+t.ID)), lucide.Pencil(), small("Edit "+t.Title)).
				Label("Edit " + t.Title).Clicked() {
				m.openTaskDetail(t)
			}
			if confirmingDel {
				confirmBtn := ui.ButtonBase(c.Key(taskBoardKey("del-confirm:"+t.ID))).Label("Confirm delete "+t.Title).
					Row().Height(22).Padding(0, 6).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).
					Background(tk.Error).TextColor(tk.PrimaryForeground).Cursor(ui.CursorPointer).Shrink(0)
				confirmBtn.Children(func() {
					ui.Text(c, locales.TasksConfirmDelete()).FontSize(11).FontWeight(600).SingleLine()
				})
				if confirmBtn.Clicked() {
					_ = m.taskStore().Delete(t.ID)
					m.taskBoard.confirmDeleteID = ""
					if m.taskBoard.detailOpen && m.taskBoard.detailDraft.ID == t.ID {
						m.taskBoard.detailOpen = false
					}
				}
				if action.ActionIcon(c.Key(taskBoardKey("del-cancel:"+t.ID)), lucide.X(), small("Cancel delete "+t.Title)).
					Label("Cancel delete " + t.Title).Clicked() {
					m.taskBoard.confirmDeleteID = ""
				}
			} else {
				if action.ActionIcon(c.Key(taskBoardKey("del:"+t.ID)), lucide.Trash2(), small(locales.SquadsDelete())).
					Label(locales.SquadsDelete() + " " + t.Title).Clicked() {
					m.taskBoard.confirmDeleteID = t.ID
				}
			}
		})
		if desc := firstLine(strings.TrimSpace(t.Description)); desc != "" {
			ui.Text(c, desc).FontSize(11).TextColor(tk.TextDescription).SingleLine()
		}
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			if t.WorkflowID != "" {
				wfName := t.WorkflowID
				for _, g := range m.allWorkflowGraphs(t.ProjectDir) {
					if g.ID == t.WorkflowID {
						wfName = g.Name
						break
					}
				}
				display.Tag(c, wfName, display.TagProps{Size: theme.Small, Color: display.TagProcessing, Icon: lucide.Workflow()}).Shrink(0)
			} else if t.Provider != "" {
				display.Tag(c, providerName(t.Provider), display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if m.taskBoard.projectFilter == "" && strings.TrimSpace(t.ProjectDir) != "" {
				display.Tag(c, m.projectDisplayName(t.ProjectDir), display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if blocked > 0 {
				display.Tag(c, locales.TasksBlockedBy(strconv.Itoa(blocked)), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
			}
			if t.WorkflowRunID != "" {
				if run, ok := m.workflowRunByID(t.WorkflowRunID); ok {
					lbl, col := wfRunStatusTag(run.Status, len(m.workflowRunApprovals(run)) > 0)
					display.Tag(c, lbl, display.TagProps{Size: theme.Small, Color: col}).Shrink(0)
				}
			} else if snap, ok := m.taskSessionSnapshot(t.SessionID); ok {
				m.taskLiveSessionBadge(c, tk, snap)
			}
		})
		ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
			if t.WorkflowRunID != "" {
				if action.Button(c.Key(taskBoardKey("open-wf:"+t.ID)), locales.TasksOpenWorkflowRun(), action.ButtonProps{
					Size: theme.Small, Variant: action.Text,
				}).Label(locales.TasksOpenWorkflowRun() + " " + t.Title).Clicked() {
					m.taskBoard.open = false
					m.taskBoard.detailOpen = false
					m.OpenWorkflowRun(t.WorkflowRunID)
				}
			} else if t.SessionID != "" {
				if action.Button(c.Key(taskBoardKey("open:"+t.ID)), locales.TasksOpenSession(), action.ButtonProps{
					Size: theme.Small, Variant: action.Text,
				}).Label(locales.TasksOpenSession() + " " + t.Title).Clicked() {
					m.taskBoard.open = false
					m.taskBoard.detailOpen = false
					m.OpenSession(t.SessionID)
				}
			}
			if t.Status == tasks.StatusTodo {
				if action.Button(c.Key(taskBoardKey("start:"+t.ID)), locales.TasksStart(), action.ButtonProps{
					Size: theme.Small, Variant: action.Primary,
				}).Label(locales.TasksStart() + " " + t.Title).Disabled(blocked > 0 || m.taskBoard.starting[t.ID]).Clicked() {
					m.startBoardTask(t)
				}
			}
			if t.Status == tasks.StatusInProgress {
				if action.Button(c.Key(taskBoardKey("rev:"+t.ID)), locales.TasksMarkReview(), action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.TasksMarkReview() + " " + t.Title).Clicked() {
					_, _ = m.taskStore().SetStatus(t.ID, tasks.StatusReview)
				}
			}
			if t.Status == tasks.StatusReview {
				if action.Button(c.Key(taskBoardKey("rework:"+t.ID)), locales.TasksRework(), action.ButtonProps{
					Size: theme.Small,
				}).Label("Rework " + t.Title).Clicked() {
					_, _ = m.taskStore().SetStatus(t.ID, tasks.StatusInProgress)
				}
			}
			if t.Status == tasks.StatusDone {
				if action.Button(c.Key(taskBoardKey("reopen:"+t.ID)), locales.TasksReopen(), action.ButtonProps{
					Size: theme.Small,
				}).Label("Reopen " + t.Title).Clicked() {
					_, _ = m.taskStore().SetStatus(t.ID, tasks.StatusInProgress)
				}
				if action.Button(c.Key(taskBoardKey("todo:"+t.ID)), locales.TasksColTodo(), action.ButtonProps{
					Size: theme.Small, Variant: action.Text,
				}).Label("Move to Todo " + t.Title).Clicked() {
					_, _ = m.taskStore().SetStatus(t.ID, tasks.StatusTodo)
				}
			}
			if t.Status != tasks.StatusDone {
				if action.Button(c.Key(taskBoardKey("done:"+t.ID)), locales.TasksMarkDone(), action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.TasksMarkDone() + " " + t.Title).Clicked() {
					m.completeBoardTask(t.ID)
				}
			}
		})
	})
}

func (m *Model) taskLiveSessionBadge(c *ui.Context, tk *theme.Tokens, snap agent.Snapshot) {
	dotCol := tk.TextTertiary
	switch snap.Status {
	case agent.StatusWorking:
		dotCol = tk.Primary
	case agent.StatusWaiting:
		dotCol = tk.Warning
	case agent.StatusDone:
		dotCol = tk.Success
	case agent.StatusFailed, agent.StatusInterrupted:
		dotCol = tk.Error
	}
	ui.Row(c).Height(20).Padding(0, 6).Gap(4).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).
		Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Shrink(0).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
		ui.Text(c, statusLabel(snap.Status)).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
	})
	branch := strings.TrimSpace(snap.Branch)
	if branch == "" {
		if b, _, _ := m.liveBranchInfo(snap); b != "" {
			branch = b
		}
	}
	if branch != "" {
		ui.Row(c).Height(20).Padding(0, 6).Gap(3).AlignItems(ui.Center).Radius(tk.BorderRadiusSM).
			Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Shrink(0).Children(func() {
			ui.Icon(c, lucide.GitBranch()).FontSize(10).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, branch).FontSize(11).TextColor(tk.TextSecondary).SingleLine().MaxWidth(130)
		})
	}
}

func (m *Model) openTaskDetail(t tasks.Task) {
	draft := t
	draft.DependsOn = slices.Clone(t.DependsOn)
	m.taskBoard.detailDraft = draft
	m.taskBoard.detailOpen = true
	m.taskBoard.confirmDeleteID = ""
}

func (m *Model) taskDetailDrawer(c *ui.Context, tk *theme.Tokens, all []tasks.Task) {
	d := &m.taskBoard.detailDraft
	providers := m.core.Providers()
	if d.Provider != "" && !slices.Contains(providers, d.Provider) {
		providers = append(slices.Clone(providers), d.Provider)
	}

	feedback.Drawer(c.Key(taskBoardKey("detail-drawer")), &m.taskBoard.detailOpen, feedback.DrawerProps{
		Title: locales.TasksDetailTitle(),
		Size:  460,
		Footer: func() {
			if action.Button(c.Key(taskBoardKey("td-cancel")), locales.NewSessionCancel(), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				m.taskBoard.detailOpen = false
			}
			if action.Button(c.Key(taskBoardKey("td-save")), locales.SquadsSave(), action.ButtonProps{
				Size: theme.Small, Variant: action.Primary,
			}).Label("Save task").Disabled(strings.TrimSpace(d.Title) == "").Clicked() {
				m.saveTaskDetail()
			}
		},
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			// Title.
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.TasksFieldTitle())
				field.Input(c.Key(taskBoardKey("td-title")), &d.Title, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.TasksAddPlaceholder(),
				}).Label("Task title")
			})

			// Description.
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.TasksFieldDesc())
				field.TextArea(c.Key(taskBoardKey("td-desc")), &d.Description, field.TextAreaProps{
					MinRows:     3,
					MaxRows:     8,
					Placeholder: locales.TasksFieldDescPlaceholder(),
				}).Label("Task description")
			})

			// Status selector (supports forward and backward transitions).
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.TasksFieldStatus())
				ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					for _, col := range taskBoardColumns() {
						st := col.status
						v := action.Default
						if d.Status == st {
							v = action.Primary
						}
						if action.Button(c.Key(taskBoardKey("td-st:"+string(st))), col.title, action.ButtonProps{
							Size: theme.Small, Variant: v,
						}).Label("Status: " + col.title).Clicked() {
							d.Status = st
						}
					}
				})
			})

			// Project Folder + Choose button.
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.TasksFieldFolder())
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Grow(1).MinWidth(0).Children(func() {
						field.Input(c.Key(taskBoardKey("td-cwd")), &d.ProjectDir, field.InputProps{
							Size:        theme.Small,
							Placeholder: m.home,
						}).Label("Project folder")
					})
					if m.pickFolder != nil {
						if action.Button(c.Key(taskBoardKey("td-cwd-pick")), locales.NewSessionChoose(), action.ButtonProps{
							Size: theme.Small,
						}).Label("Choose task folder").Disabled(m.taskBoard.detailPicking).Shrink(0).Clicked() {
							m.chooseTaskDetailFolder()
						}
					}
				})
			})

			// Provider selector.
			if len(providers) > 0 {
				ui.Column(c).Gap(4).Children(func() {
					formLabel(c, tk, locales.SquadsFieldEngine())
					ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						for _, p := range providers {
							prov := p
							v := action.Default
							if d.Provider == prov {
								v = action.Primary
							}
							if action.Button(c.Key(taskBoardKey("td-prov:"+string(prov))), providerName(prov), action.ButtonProps{
								Size: theme.Small, Variant: v,
							}).Label("Provider: " + providerName(prov)).Clicked() {
								d.Provider = prov
							}
						}
					})
				})
			}

			// Optional Workflow Template binding.
			if graphs := m.allWorkflowGraphs(d.ProjectDir); len(graphs) > 0 {
				ui.Column(c).Gap(4).Children(func() {
					formLabel(c, tk, locales.TasksFieldWorkflow())
					opts := make([]pickOption, 0, len(graphs)+1)
					opts = append(opts, pickOption{Value: "", Label: locales.TasksModeSingleAgent()})
					for _, g := range graphs {
						opts = append(opts, pickOption{Value: g.ID, Label: g.Name})
					}
					picker(c.Key(taskBoardKey("td-wf")), &d.WorkflowID, opts, pickerProps{Small: true}).Label(locales.TasksFieldWorkflow())
				})
			}

			// Worktree & AutoStart toggles.
			ui.Row(c).Gap(16).Wrap().AlignItems(ui.Center).Children(func() {
				choice.Checkbox(c.Key(taskBoardKey("td-wt")), &d.Worktree, locales.TasksIsolateWorktree(), choice.CheckboxProps{})
				choice.Checkbox(c.Key(taskBoardKey("td-auto")), &d.AutoStart, locales.TasksAutoStart(), choice.CheckboxProps{})
			})

			// Dependencies multi-select (excludes self and cycles).
			ui.Column(c).Gap(6).Children(func() {
				formLabel(c, tk, locales.TasksFieldDependsOn())
				var candidates []tasks.Task
				for _, cand := range all {
					if cand.ID == d.ID {
						continue
					}
					if wouldCreateTaskCycle(all, d.ID, cand.ID) {
						continue
					}
					candidates = append(candidates, cand)
				}
				if len(candidates) == 0 {
					ui.Text(c, locales.TasksNoEligibleDeps()).FontSize(12).TextColor(tk.TextTertiary)
				} else {
					for _, cand := range candidates {
						depID := cand.ID
						checked := slices.Contains(d.DependsOn, depID)
						cb := choice.Checkbox(c.Key(taskBoardKey("td-dep:"+depID)), &checked, cand.Title, choice.CheckboxProps{})
						cb.Label("Depend on " + cand.Title)
						cb.OnClick(func() {
							if slices.Contains(d.DependsOn, depID) {
								d.DependsOn = slices.DeleteFunc(d.DependsOn, func(id string) bool { return id == depID })
							} else {
								d.DependsOn = append(d.DependsOn, depID)
							}
						})
					}
				}
			})

			// Linked live session section.
			if d.SessionID != "" {
				ui.Column(c).Gap(6).Padding(10, 12).Radius(tk.BorderRadius).
					Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, locales.TasksLinkedSession()).FontSize(12).FontWeight(600).TextColor(tk.TextSecondary)
						if snap, ok := m.taskSessionSnapshot(d.SessionID); ok {
							m.taskLiveSessionBadge(c, tk, snap)
						}
						ui.Spacer(c)
						if action.Button(c.Key(taskBoardKey("td-open-sess")), locales.TasksOpenSession(), action.ButtonProps{
							Size: theme.Small, Variant: action.Primary,
						}).Clicked() {
							m.taskBoard.detailOpen = false
							m.taskBoard.open = false
							m.OpenSession(d.SessionID)
						}
					})
				})
			}
		})
	})
}

func (m *Model) chooseTaskDetailFolder() {
	if m.taskBoard.detailPicking || m.pickFolder == nil {
		return
	}
	if m.post == nil {
		path, err := m.pickFolder()
		if err != nil {
			slog.Warn("task detail folder picker failed", "error", err)
			return
		}
		if path != "" {
			m.taskBoard.detailDraft.ProjectDir = path
		}
		return
	}
	m.taskBoard.detailPicking = true
	pick, post := m.pickFolder, m.post
	m.background(func() {
		path, err := pick()
		m.toMain(post, func() {
			m.taskBoard.detailPicking = false
			if err != nil {
				slog.Warn("task detail folder picker failed", "error", err)
				return
			}
			if path != "" {
				m.taskBoard.detailDraft.ProjectDir = path
			}
		})
	})
}

func (m *Model) saveTaskDetail() {
	d := m.taskBoard.detailDraft
	d.Title = strings.TrimSpace(d.Title)
	if d.Title == "" {
		return
	}
	d.ProjectDir = strings.TrimSpace(d.ProjectDir)

	all := m.taskStore().List()
	var cleanDeps []string
	for _, depID := range d.DependsOn {
		if depID == "" || depID == d.ID || slices.Contains(cleanDeps, depID) {
			continue
		}
		if wouldCreateTaskCycle(all, d.ID, depID) {
			continue
		}
		cleanDeps = append(cleanDeps, depID)
	}
	d.DependsOn = cleanDeps

	prev, existed := m.taskStore().ByID(d.ID)
	becameDone := (!existed || prev.Status != tasks.StatusDone) && d.Status == tasks.StatusDone
	if becameDone {
		saveDraft := d
		if existed {
			saveDraft.Status = prev.Status
		} else {
			saveDraft.Status = tasks.StatusTodo
		}
		saved, err := m.taskStore().Save(saveDraft)
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.completeBoardTask(saved.ID)
	} else {
		if _, err := m.taskStore().Save(d); err != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
	}
	m.taskBoard.detailOpen = false
}

// wouldCreateTaskCycle reports whether adding candidateDepID as a prerequisite
// of taskID would create a cycle in the dependency graph.
func wouldCreateTaskCycle(all []tasks.Task, taskID, candidateDepID string) bool {
	if taskID == "" || candidateDepID == "" {
		return false
	}
	if taskID == candidateDepID {
		return true
	}
	depsByID := make(map[string][]string, len(all))
	for _, t := range all {
		depsByID[t.ID] = t.DependsOn
	}
	visited := map[string]bool{}
	stack := []string{candidateDepID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == taskID {
			return true
		}
		if visited[cur] {
			continue
		}
		visited[cur] = true
		for _, next := range depsByID[cur] {
			if !visited[next] {
				stack = append(stack, next)
			}
		}
	}
	return false
}

func (m *Model) addBoardTask() {
	title := strings.TrimSpace(m.taskBoard.title)
	if title == "" {
		return
	}
	cwd := strings.TrimSpace(m.taskBoard.projectFilter)
	if cwd == "" {
		cwd = m.lastCwd
		if s, ok := m.Selected(); ok && projectOf(s) != "" {
			cwd = projectOf(s)
		}
		if cwd == "" {
			cwd = m.home
		}
	}
	var deps []string
	if m.taskBoard.dependsOn != "" {
		deps = []string{m.taskBoard.dependsOn}
	}
	_, _ = m.taskStore().Save(tasks.Task{
		Title:      title,
		ProjectDir: cwd,
		Provider:   m.taskBoard.provider,
		WorkflowID: m.taskBoard.workflowID,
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

	cwd := t.ProjectDir
	if cwd == "" {
		cwd = m.home
	}
	prompt := t.Title
	if strings.TrimSpace(t.Description) != "" {
		prompt += "\n\n" + t.Description
	}

	// If bound to a Workflow template and the headless workflow engine is wired,
	// launch a workflow run instead of a single agent session.
	if strings.TrimSpace(t.WorkflowID) != "" && m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Start != nil {
		var graph config.WorkflowGraph
		found := false
		for _, g := range m.allWorkflowGraphs(cwd) {
			if g.ID == t.WorkflowID {
				graph = g.Clone()
				found = true
				break
			}
		}
		if found {
			startFn := m.settings.hooks.WorkflowsRun.Start
			envVars, _ := m.projectAndAccountEnv(cwd, t.Provider)
			req := wfengine.RunRequest{
				Graph:    graph,
				Title:    t.Title,
				Task:     prompt,
				Cwd:      cwd,
				Worktree: t.Worktree || graph.Worktree,
				Env:      envVars,
				Trigger:  "task_board",
			}
			runWF := func() (wfengine.RunRecord, bool, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				rec, err := startFn(ctx, req)
				if err != nil && (req.Worktree || req.Graph.Worktree) && isNonGitWorktreeErr(err) {
					retryReq := req
					retryReq.Worktree = false
					g := req.Graph.Clone()
					g.Worktree = false
					for i := range g.Nodes {
						g.Nodes[i].Worktree = false
					}
					retryReq.Graph = g
					rec, err = startFn(ctx, retryReq)
					return rec, true, err
				}
				return rec, false, err
			}
			finishWF := func(rec wfengine.RunRecord, fellBackNoWT bool, err error) {
				delete(m.taskBoard.starting, t.ID)
				if err != nil {
					m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
					return
				}
				cur, stillExists := m.taskStore().ByID(t.ID)
				if !stillExists {
					return
				}
				if fellBackNoWT {
					cur.Worktree = false
				}
				cur.WorkflowRunID = rec.ID
				cur.Status = tasks.StatusInProgress
				_, _ = m.taskStore().Save(cur)
				m.upsertWorkflowRun(rec)
				m.Refresh()
				m.toast(feedback.ToastProps{Title: locales.TasksStartedToast(cur.Title), Type: feedback.ToastSuccess})
			}
			if m.post == nil || m.background == nil {
				rec, fellBack, err := runWF()
				finishWF(rec, fellBack, err)
				return
			}
			post := m.post
			m.background(func() {
				rec, fellBack, err := runWF()
				m.toMain(post, func() { finishWF(rec, fellBack, err) })
			})
			return
		}
	}

	prov := t.Provider
	if prov == "" {
		if ps := m.core.Providers(); len(ps) > 0 {
			prov = ps[0]
		} else {
			prov = agent.Claude
		}
	}
	extraEnv, setupScript := m.projectAndAccountEnv(cwd, prov)
	model := m.defaultModelIn(prov, cwd)
	run := func() (string, bool, error) {
		req := app.NewSessionRequest{
			Provider:    prov,
			Cwd:         cwd,
			Model:       model,
			Permission:  m.defaultPermissionIn(prov, cwd),
			Worktree:    t.Worktree,
			Env:         extraEnv,
			SetupScript: setupScript,
		}
		fellBackNoWT := false
		id, err := m.core.NewSession(req)
		if err != nil && req.Worktree && isNonGitWorktreeErr(err) {
			req.Worktree = false
			fellBackNoWT = true
			id, err = m.core.NewSession(req)
		}
		if err != nil {
			return "", false, err
		}
		_ = m.core.Rename(id, t.Title)
		if err := m.core.Send(id, prompt); err != nil {
			slog.Warn("board task send failed", "task", t.ID, "error", err)
		}
		return id, fellBackNoWT, nil
	}
	finish := func(id string, fellBackNoWT bool, err error) {
		delete(m.taskBoard.starting, t.ID)
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.ComposerSendFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		cur, stillExists := m.taskStore().ByID(t.ID)
		if !stillExists {
			return
		}
		if fellBackNoWT {
			cur.Worktree = false
		}
		cur.SessionID = id
		cur.Status = tasks.StatusInProgress
		_, _ = m.taskStore().Save(cur)
		m.Refresh()
		m.toast(feedback.ToastProps{Title: locales.TasksStartedToast(cur.Title), Type: feedback.ToastSuccess})
	}
	if m.post == nil {
		id, fellBack, err := run()
		finish(id, fellBack, err)
		return
	}
	post := m.post
	m.background(func() {
		id, fellBack, err := run()
		post(func() { finish(id, fellBack, err) })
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
