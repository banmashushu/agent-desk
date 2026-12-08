package view

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

type wfLaunchKey string

// openWorkflowLaunchModal opens the lightweight "Run Workflow" dialog so users
// can start a new concurrent workflow run without switching into the 2D editor.
func (m *Model) openWorkflowLaunchModal(preferredTemplateID, preferredCwd string) {
	cwd := strings.TrimSpace(preferredCwd)
	if cwd == "" {
		cwd = strings.TrimSpace(m.wfCanvas.cwd)
	}
	if cwd == "" {
		if s, ok := m.Selected(); ok && projectOf(s) != "" {
			cwd = projectOf(s)
		} else if m.lastCwd != "" {
			cwd = m.lastCwd
		} else {
			cwd = m.home
		}
	}
	m.wfCanvas.launchCwd = cwd
	m.wfCanvas.launchTitle = ""
	m.wfCanvas.launchTask = ""
	m.wfCanvas.launchTemplateMenuOpen = false
	m.wfCanvas.launchCwdMenuOpen = false

	graphs := m.allWorkflowGraphs(cwd)
	tplID := strings.TrimSpace(preferredTemplateID)
	if tplID == "" {
		tplID = strings.TrimSpace(m.wfCanvas.launchTemplateID)
	}
	var chosen config.WorkflowGraph
	var found bool
	if tplID != "" {
		chosen, found = graphs.Find(tplID)
	}
	if !found && len(graphs) > 0 {
		chosen = graphs[0]
		found = true
	}
	if found {
		m.wfCanvas.launchTemplateID = chosen.ID
		m.wfCanvas.launchWorktree = chosen.Worktree
	} else {
		m.wfCanvas.launchTemplateID = ""
		m.wfCanvas.launchWorktree = false
	}
	m.wfCanvas.launchOpen = true
}

func (m *Model) wfLaunchModal(c *ui.Context, tk *theme.Tokens) {
	if !m.wfCanvas.launchOpen {
		closedDialog(c, &m.wfCanvas.launchOpen)
		return
	}

	graphs := m.allWorkflowGraphs(m.wfCanvas.launchCwd)
	selected, ok := graphs.Find(m.wfCanvas.launchTemplateID)
	if !ok && len(graphs) > 0 {
		selected = graphs[0]
		m.wfCanvas.launchTemplateID = selected.ID
		m.wfCanvas.launchWorktree = selected.Worktree
		ok = true
	}

	feedback.Modal(c, &m.wfCanvas.launchOpen, feedback.ModalProps{
		Title:    locales.WfLaunchTitle(),
		Width:    580,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			// 1. Workflow template picker.
			ui.Column(c).Gap(5).Children(func() {
				ui.Text(c, locales.WfLaunchTemplateLabel()).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary)
				items := make([]overlay.MenuItem, 0, len(graphs)+1)
				for i, g := range graphs {
					icon := lucide.Sparkles()
					if !g.BuiltIn {
						if i > 0 && graphs[i-1].BuiltIn {
							items = append(items, overlay.MenuItem{Divider: true})
						}
						icon = lucide.Bookmark()
					}
					items = append(items, overlay.MenuItem{Key: g.ID, Label: g.Name, Icon: icon})
				}
				triggerName := locales.WfCanvasTemplates()
				if ok {
					triggerName = selected.Name
				}
				open := m.wfCanvas.launchTemplateMenuOpen
				picked := overlay.DropdownMenu(c.Key(wfLaunchKey("tpl")), &open, overlay.DropdownMenuProps{Items: items}, func(el ui.Element) {
					el.Label(locales.WfLaunchTemplateLabel()).Row().Gap(8).Padding(7, 10).Radius(tk.BorderRadiusSM).
						Border(1, tk.BorderSecondary).Background(tk.BgContainer).AlignItems(ui.Center).Cursor(ui.CursorPointer).Children(func() {
						ui.Icon(c, lucide.Workflow()).FontSize(14).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, triggerName).Grow(1).MinWidth(0).FontSize(13).FontWeight(500).TextColor(tk.Text).SingleLine()
						if ok {
							display.Tag(c, locales.WfLaunchNodeCount(strconv.Itoa(len(selected.Nodes))), display.TagProps{Size: theme.Small}).Shrink(0)
						}
						ui.Icon(c, lucide.ChevronDown()).FontSize(13).TextColor(tk.TextTertiary).Shrink(0)
					})
				})
				m.wfCanvas.launchTemplateMenuOpen = open
				if g, found := graphs.Find(picked); found {
					m.wfCanvas.launchTemplateID = g.ID
					m.wfCanvas.launchWorktree = g.Worktree
					selected = g
					ok = true
				}
				if ok && strings.TrimSpace(selected.Description) != "" {
					ui.Text(c, selected.Description).FontSize(11.5).TextColor(tk.TextDescription)
				}
			})

			// 2. Project directory picker + editable path.
			ui.Column(c).Gap(5).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.NewSessionFolder()).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary)
					ui.Spacer(c)
					if projects := m.allSidebarProjects(); len(projects) > 0 {
						pItems := make([]overlay.MenuItem, 0, len(projects))
						for _, p := range projects {
							pItems = append(pItems, overlay.MenuItem{
								Key:   p,
								Label: fmt.Sprintf("%s  (%s)", m.projectDisplayName(p), filepath.Base(p)),
								Icon:  lucide.Folder(),
							})
						}
						pOpen := m.wfCanvas.launchCwdMenuOpen
						pickedDir := overlay.DropdownMenu(c.Key(wfLaunchKey("cwd-menu")), &pOpen, overlay.DropdownMenuProps{Items: pItems}, func(el ui.Element) {
							el.Label(locales.WfLaunchPickProject()).Row().Gap(4).Padding(2, 6).Radius(tk.BorderRadiusSM).
								Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).AlignItems(ui.Center).Cursor(ui.CursorPointer).Children(func() {
								ui.Icon(c, lucide.Folder()).FontSize(11).TextColor(tk.TextDescription)
								ui.Text(c, locales.WfLaunchPickProject()).FontSize(11).TextColor(tk.TextSecondary)
								ui.Icon(c, lucide.ChevronDown()).FontSize(11).TextColor(tk.TextTertiary)
							})
						})
						m.wfCanvas.launchCwdMenuOpen = pOpen
						if pickedDir != "" {
							m.wfCanvas.launchCwd = pickedDir
						}
					}
				})
				field.Input(c.Key(wfLaunchKey("cwd")), &m.wfCanvas.launchCwd, field.InputProps{
					Size:        theme.Small,
					Placeholder: m.home,
				}).Label(locales.NewSessionFolder())
			})

			// 3. Optional short requirement title.
			ui.Column(c).Gap(5).Children(func() {
				ui.Text(c, locales.WfLaunchTitleField()).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary)
				field.Input(c.Key(wfLaunchKey("title")), &m.wfCanvas.launchTitle, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.WfLaunchTitlePlaceholder(),
				}).Label(locales.WfLaunchTitleField())
			})

			// 4. Requirement / task prompt.
			ui.Column(c).Gap(5).Children(func() {
				ui.Text(c, locales.WfRunsTaskLabel()).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary)
				field.TextArea(c.Key(wfLaunchKey("task")), &m.wfCanvas.launchTask, field.TextAreaProps{
					Placeholder: locales.WfCanvasTaskPlaceholder(),
				}).Height(110).Label(locales.WfRunsTaskLabel())
			})

			// 5. Worktree toggle.
			choice.Checkbox(c.Key(wfLaunchKey("wt")), &m.wfCanvas.launchWorktree, locales.TasksIsolateWorktree(), choice.CheckboxProps{})

			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			// Footer actions.
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if ok {
					if action.Button(c.Key(wfLaunchKey("edit-tpl")), locales.WfRunsEditTemplate(), action.ButtonProps{
						Size: theme.Small,
					}).Clicked() {
						m.loadWorkflowGraph(selected)
						m.wfCanvas.cwd = m.wfCanvas.launchCwd
						m.wfCanvas.task = m.wfCanvas.launchTask
						m.wfCanvas.tab = wfTabTemplates
						m.wfCanvas.launchOpen = false
					}
				}
				ui.Spacer(c)
				if action.Button(c.Key(wfLaunchKey("cancel")), locales.WfCanvasCancelConnect(), action.ButtonProps{
					Size: theme.Small,
				}).Clicked() {
					m.wfCanvas.launchOpen = false
				}
				canLaunch := ok && strings.TrimSpace(m.wfCanvas.launchTask) != ""
				if action.Button(c.Key(wfLaunchKey("submit")), locales.WfLaunchStart(), action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Primary,
				}).Disabled(!canLaunch).Clicked() {
					m.submitWorkflowLaunchModal(selected)
				}
			})
		})
	})
}

func (m *Model) submitWorkflowLaunchModal(g config.WorkflowGraph) {
	cwd := strings.TrimSpace(m.wfCanvas.launchCwd)
	if cwd == "" {
		cwd = m.home
	}
	task := strings.TrimSpace(m.wfCanvas.launchTask)
	if task == "" {
		m.toast(feedback.ToastProps{Title: locales.WfCanvasNeedTask(), Type: feedback.ToastWarning})
		return
	}
	if m.hasHeadlessWorkflowEngine() {
		if _, err := m.startWorkflowRunWithTitle(g, cwd, m.wfCanvas.launchTitle, task, m.wfCanvas.launchWorktree, "launch_modal"); err != nil {
			return
		}
		m.wfCanvas.launchOpen = false
		m.wfCanvas.open = true
		m.wfCanvas.tab = wfTabRuns
		return
	}
	// Offline fallback without headless engine hook.
	m.loadWorkflowGraph(g)
	m.wfCanvas.cwd = cwd
	m.wfCanvas.task = task
	m.wfCanvas.graph.Worktree = m.wfCanvas.launchWorktree
	m.wfCanvas.launchOpen = false
	_ = m.startWorkflowCanvas()
}
