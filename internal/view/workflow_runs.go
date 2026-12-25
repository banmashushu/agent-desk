package view

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

type (
	wfRunKey  string
	wfStepKey string
)

type wfRunApproval struct {
	nodeID    string
	nodeTitle string
	sessionID string
	approval  agent.Approval
}

// wfHubHeader renders the top header bar for the Multi-Engine Runs Monitor &
// Declarative Blocks/Playbooks Hub.
func (m *Model) wfHubHeader(c *ui.Context, tk *theme.Tokens) {
	active := m.activeWorkflowRunCount()
	totalRuns := len(m.wfCanvas.runs)

	ui.Row(c).Height(44).Shrink(0).PaddingX(14).Gap(10).AlignItems(ui.Center).
		Background(tk.BgContainerSecondary).Children(func() {
		ui.Icon(c, lucide.Workflow()).FontSize(15).TextColor(tk.Primary).Shrink(0)
		ui.Text(c, locales.WfCanvasOpen()).FontSize(14).FontWeight(600).TextColor(tk.Text).SingleLine().Shrink(0)

		ui.Row(c).Gap(4).Padding(3).Radius(tk.BorderRadius).Background(tk.FillQuaternary).Shrink(0).Children(func() {
			runsLabel := locales.WfTabRuns()
			if totalRuns > 0 {
				runsLabel = fmt.Sprintf("%s (%d)", runsLabel, totalRuns)
			}
			runsActive := m.wfCanvas.hubTab == wfHubTabRuns
			runsBtn := ui.ButtonBase(c.Key(wfRunKey("tab-runs"))).Label(runsLabel).
				Row().Gap(6).Padding(4, 10).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if runsActive {
				runsBtn.Background(tk.BgContainer).Border(1, tk.BorderSecondary)
			} else if runsBtn.Hovered() {
				runsBtn.Background(tk.FillTertiary)
			}
			runsBtn.Children(func() {
				txtCol := tk.TextSecondary
				if runsActive {
					txtCol = tk.Text
				}
				ui.Text(c, runsLabel).FontSize(12).FontWeight(500).TextColor(txtCol).SingleLine()
				if active > 0 {
					display.Tag(c, locales.WfRunsActiveCount(strconv.Itoa(active)), display.TagProps{
						Size:  theme.Small,
						Color: display.TagProcessing,
					}).Shrink(0)
				}
			})
			if runsBtn.Clicked() {
				m.syncWorkflowRuns()
				m.wfCanvas.hubTab = wfHubTabRuns
			}

			blkActive := m.wfCanvas.hubTab == wfHubTabBlocks
			blkBtn := ui.ButtonBase(c.Key(wfRunKey("tab-blocks"))).Label(locales.WfHubTabBlocks()).
				Row().Gap(5).Padding(4, 10).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if blkActive {
				blkBtn.Background(tk.BgContainer).Border(1, tk.BorderSecondary)
			} else if blkBtn.Hovered() {
				blkBtn.Background(tk.FillTertiary)
			}
			blkBtn.Children(func() {
				txtCol := tk.TextSecondary
				if blkActive {
					txtCol = tk.Text
				}
				ui.Text(c, locales.WfHubTabBlocks()).FontSize(12).FontWeight(500).TextColor(txtCol).SingleLine()
			})
			if blkBtn.Clicked() {
				m.wfCanvas.hubTab = wfHubTabBlocks
			}
		})

		ui.Spacer(c)

		if m.wfCanvas.hubTab == wfHubTabRuns {
			if action.Button(c, locales.WfRunsNewFromTemplate(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Shrink(0).Clicked() {
				m.openWorkflowLaunchModal("", "")
			}
		} else {
			if action.Button(c.Key(wfRunKey("new-custom-block")), locales.BlocksHubNewBlockBtn(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Shrink(0).Clicked() {
				m.wfCanvas.blockFormOpen = !m.wfCanvas.blockFormOpen
				if m.wfCanvas.blockDraftCat == "" {
					m.wfCanvas.blockDraftCat = string(blocks.CategoryVerify)
				}
				if m.wfCanvas.blockDraftExec == "" {
					m.wfCanvas.blockDraftExec = string(blocks.ExecutorShell)
				}
			}
		}

		if action.ActionIcon(c, lucide.X(), small(locales.ChangesClose())).Label(locales.ChangesClose()).Clicked() {
			m.wfCanvas.open = false
		}
	})
}

func (m *Model) wfRunsView(c *ui.Context, tk *theme.Tokens) {
	filtered := m.filteredWorkflowRuns()
	// Keep selection valid; default to the first visible run.
	if m.wfCanvas.selectedRunID != "" {
		found := false
		for _, r := range filtered {
			if r.ID == m.wfCanvas.selectedRunID {
				found = true
				break
			}
		}
		if !found {
			if _, ok := m.workflowRunByID(m.wfCanvas.selectedRunID); !ok {
				m.wfCanvas.selectedRunID = ""
			}
		}
	}
	if m.wfCanvas.selectedRunID == "" && len(filtered) > 0 {
		m.wfCanvas.selectedRunID = filtered[0].ID
	}

	ui.Row(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		m.wfRunsListPane(c, tk, filtered)
		ui.Box(c).Width(1).Shrink(0).Background(tk.BorderSecondary)
		m.wfRunDetailPane(c, tk)
	})
}

type wfRunTemplateCount struct {
	name  string
	count int
}

func (m *Model) workflowRunTemplates() []wfRunTemplateCount {
	var order []string
	counts := map[string]int{}
	for _, r := range m.wfCanvas.runs {
		name := strings.TrimSpace(r.WorkflowName)
		if name == "" {
			continue
		}
		if _, seen := counts[name]; !seen {
			order = append(order, name)
		}
		counts[name]++
	}
	out := make([]wfRunTemplateCount, 0, len(order))
	for _, name := range order {
		out = append(out, wfRunTemplateCount{name: name, count: counts[name]})
	}
	return out
}

func (m *Model) filteredWorkflowRuns() []wfengine.RunRecord {
	q := strings.ToLower(strings.TrimSpace(m.wfCanvas.runsQuery))
	tplFilter := strings.TrimSpace(m.wfCanvas.runsTemplateFilter)
	out := make([]wfengine.RunRecord, 0, len(m.wfCanvas.runs))
	for _, r := range m.wfCanvas.runs {
		if tplFilter != "" && strings.TrimSpace(r.WorkflowName) != tplFilter {
			continue
		}
		switch m.wfCanvas.runsFilter {
		case wfFilterActive:
			if r.Status.Terminal() && len(m.workflowRunApprovals(r)) == 0 {
				continue
			}
		case wfFilterFinished:
			if !r.Status.Terminal() {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(r.DisplayTitle() + "\n" + r.Task + "\n" + r.WorkflowName + "\n" + r.Cwd + "\n" + r.WorktreeRef + "\n" + r.ID)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func (m *Model) wfRunsListPane(c *ui.Context, tk *theme.Tokens, runs []wfengine.RunRecord) {
	templates := m.workflowRunTemplates()
	if m.wfCanvas.runsTemplateFilter != "" {
		found := false
		for _, t := range templates {
			if t.name == m.wfCanvas.runsTemplateFilter {
				found = true
				break
			}
		}
		if !found {
			m.wfCanvas.runsTemplateFilter = ""
		}
	}

	ui.Column(c).Width(328).Shrink(0).MinHeight(0).Background(tk.BgContainerSecondary).Children(func() {
		// Search input so users can distinguish many runs of the same template instantly.
		ui.Row(c).Shrink(0).Padding(10, 12, 0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			field.Input(c.Key(wfRunKey("search")), &m.wfCanvas.runsQuery, field.InputProps{
				Size:        theme.Small,
				Placeholder: locales.WfRunsSearchPlaceholder(),
			}).Grow(1).MinWidth(0).Label(locales.WfRunsSearchPlaceholder())
			if strings.TrimSpace(m.wfCanvas.runsQuery) != "" {
				if action.ActionIcon(c.Key(wfRunKey("search-clear")), lucide.X(), small(locales.ChangesClose())).Label(locales.ChangesClose()).Clicked() {
					m.wfCanvas.runsQuery = ""
				}
			}
		})

		// Filter by template dropdown (shown whenever at least one template has runs).
		if len(templates) > 0 {
			ui.Row(c).Shrink(0).Padding(8, 12, 0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
				items := make([]overlay.MenuItem, 0, len(templates)+2)
				items = append(items, overlay.MenuItem{
					Key:   "__all__",
					Label: fmt.Sprintf("%s (%d)", locales.WfRunsAllTemplates(), len(m.wfCanvas.runs)),
					Icon:  lucide.Workflow(),
				})
				items = append(items, overlay.MenuItem{Divider: true})
				for _, t := range templates {
					items = append(items, overlay.MenuItem{
						Key:   t.name,
						Label: fmt.Sprintf("%s (%d)", t.name, t.count),
						Icon:  lucide.Bookmark(),
					})
				}
				triggerLabel := locales.WfRunsAllTemplates()
				if m.wfCanvas.runsTemplateFilter != "" {
					triggerLabel = m.wfCanvas.runsTemplateFilter
				}
				open := m.wfCanvas.runsTemplateMenuOpen
				chosen := overlay.DropdownMenu(c.Key(wfRunKey("tpl-filter")), &open, overlay.DropdownMenuProps{Items: items}, func(el ui.Element) {
					el.Label(locales.WfRunsFilterTemplate()).Row().Grow(1).MinWidth(0).Gap(6).Padding(4, 8).
						Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).Background(tk.BgContainer).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Children(func() {
						ui.Icon(c, lucide.Workflow()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
						ui.Text(c, triggerLabel).Grow(1).MinWidth(0).FontSize(11.5).TextColor(tk.Text).SingleLine()
						ui.Icon(c, lucide.ChevronDown()).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
					})
				})
				m.wfCanvas.runsTemplateMenuOpen = open
				if chosen == "__all__" {
					m.wfCanvas.runsTemplateFilter = ""
				} else if chosen != "" {
					m.wfCanvas.runsTemplateFilter = chosen
				}
				if m.wfCanvas.runsTemplateFilter != "" {
					if action.ActionIcon(c.Key(wfRunKey("tpl-clear")), lucide.X(), small(locales.WfRunsAllTemplates())).Label(locales.WfRunsAllTemplates()).Clicked() {
						m.wfCanvas.runsTemplateFilter = ""
					}
				}
			})
		}
		// Filter bar + batch Clear History action.
		finishedCount := 0
		for _, r := range m.wfCanvas.runs {
			if r.Status.Terminal() {
				finishedCount++
			}
		}
		if finishedCount == 0 {
			m.wfCanvas.confirmClearHistory = false
		}
		ui.Row(c).Shrink(0).Padding(10, 12, 8, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			for _, f := range []struct {
				val   wfRunsFilter
				label string
			}{
				{wfFilterAll, locales.WfRunsFilterAll()},
				{wfFilterActive, locales.WfRunsFilterActive()},
				{wfFilterFinished, locales.WfRunsFilterFinished()},
			} {
				selected := m.wfCanvas.runsFilter == f.val
				variant := action.Default
				if selected {
					variant = action.Primary
				}
				if action.Button(c.Key(wfRunKey("filter:"+strconv.Itoa(int(f.val)))), f.label, action.ButtonProps{
					Size:    theme.Small,
					Variant: variant,
				}).Shrink(0).Clicked() {
					m.wfCanvas.runsFilter = f.val
					m.wfCanvas.confirmClearHistory = false
				}
			}
			ui.Spacer(c)
			if finishedCount > 0 {
				lbl := locales.WfRunsClearHistory()
				variant := action.Default
				if m.wfCanvas.confirmClearHistory {
					lbl = locales.TasksConfirmDelete()
					variant = action.Primary
				}
				if action.Button(c.Key(wfRunKey("clear-history")), lbl, action.ButtonProps{
					Size:    theme.Small,
					Variant: variant,
				}).Shrink(0).Clicked() {
					if m.wfCanvas.confirmClearHistory {
						m.clearFinishedWorkflowRuns()
					} else {
						m.wfCanvas.confirmClearHistory = true
					}
				}
			}
		})
		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

		if len(runs) == 0 {
			ui.Column(c).Grow(1).Basis(0).MinHeight(0).Center().Padding(24).Gap(10).Children(func() {
				ui.Icon(c, lucide.Workflow()).FontSize(28).TextColor(tk.TextTertiary)
				hasFilter := strings.TrimSpace(m.wfCanvas.runsQuery) != "" || m.wfCanvas.runsTemplateFilter != "" || m.wfCanvas.runsFilter != wfFilterAll
				emptyMsg := locales.WfRunsEmpty()
				if hasFilter {
					emptyMsg = locales.SidebarNoMatch()
				}
				ui.Text(c, emptyMsg).FontSize(13).TextColor(tk.TextSecondary)
				if hasFilter {
					if action.Button(c.Key(wfRunKey("reset-filters")), locales.WfRunsResetFilters(), action.ButtonProps{
						Size: theme.Small,
					}).Clicked() {
						m.wfCanvas.runsQuery = ""
						m.wfCanvas.runsTemplateFilter = ""
						m.wfCanvas.runsFilter = wfFilterAll
					}
				} else {
					if action.Button(c, locales.WfRunsNewFromTemplate(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Clicked() {
						m.openWorkflowLaunchModal("", "")
					}
				}
			})
			return
		}

		ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Padding(8).Gap(6).Children(func() {
			for _, r := range runs {
				m.wfRunListCard(c, tk, r)
			}
		})
	})
}

func (m *Model) wfRunListCard(c *ui.Context, tk *theme.Tokens, r wfengine.RunRecord) {
	selected := r.ID == m.wfCanvas.selectedRunID
	done, total, currentTitle := workflowRunProgress(r)
	approvals := m.workflowRunApprovals(r)
	needsUser := r.Status == wfengine.RunWaitingGate || len(approvals) > 0

	borderCol := tk.BorderSecondary
	bgCol := tk.BgContainer
	if selected {
		borderCol = tk.Primary
		bgCol = tk.PrimaryBg
	} else if needsUser {
		borderCol = tk.WarningBorder
	}

	title := r.DisplayTitle()
	tplName := strings.TrimSpace(r.WorkflowName)
	if tplName == "" {
		tplName = locales.WfCanvasTitle()
	}

	ui.Column(c.Key(wfRunKey("card:"+r.ID))).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
		Border(1, borderCol).Background(bgCol).Children(func() {
		// Row 1: Requirement / Run title FIRST (bold) + inline Stop / Retry / Rerun / Delete actions.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			hdrBtn := ui.ButtonBase(c.Key(wfRunKey("pick:" + r.ID))).Label(title + " " + tplName).
				Row().Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			hdrBtn.Children(func() {
				m.wfRunStatusIcon(c, tk, r.Status, len(approvals) > 0, 13)
				ui.Text(c, title).Grow(1).MinWidth(0).FontSize(12.5).FontWeight(600).TextColor(tk.Text).SingleLine()
			})
			if hdrBtn.Clicked() {
				m.wfCanvas.selectedRunID = r.ID
				if m.wfCanvas.renamingRunID != r.ID {
					m.wfCanvas.renamingRunID = ""
				}
			}
			if !r.Status.Terminal() {
				if action.ActionIcon(c.Key(wfRunKey("list-stop:"+r.ID)), lucide.Square(), small(locales.WfCanvasStop())).Label(locales.WfCanvasStop() + " " + r.ID).Clicked() {
					m.stopWorkflowRun(r.ID)
				}
			} else {
				if wfRunCanRetryFailed(r) && m.canRetryWorkflowFailed() {
					if action.ActionIcon(c.Key(wfRunKey("list-retry:"+r.ID)), lucide.RotateCcw(), small(locales.WfRunsRetryFailed())).Label(locales.WfRunsRetryFailed() + " " + r.ID).Clicked() {
						if _, _, updated := m.latestWorkflowTemplateForRunFresh(r); updated && m.canSyncTemplateOnRerun() {
							m.wfCanvas.selectedRunID = r.ID
							m.openWorkflowRerunModalWithSync(r, "", true)
						} else {
							m.retryWorkflowRunFromFailed(r, "")
						}
					}
				}
				if action.ActionIcon(c.Key(wfRunKey("list-rerun:"+r.ID)), lucide.Play(), small(locales.WfRunsRunAgain())).Label(locales.WfRunsRunAgain() + " " + r.ID).Clicked() {
					m.rerunWorkflowRun(r)
				}
				if action.ActionIcon(c.Key(wfRunKey("list-del:"+r.ID)), lucide.Trash2(), small(locales.WfRunsDelete())).Label(locales.WfRunsDelete() + " " + r.ID).Clicked() {
					m.deleteWorkflowRun(r.ID)
				}
			}
		})

		// Clickable body for selecting the run.
		bodyBtn := ui.ButtonBase(c.Key(wfRunKey("body:" + r.ID))).Label(r.Task).
			Column().Gap(5).Cursor(ui.CursorPointer)
		bodyBtn.Children(func() {
			// Row 2: Template badge + start time + duration + folder.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				display.Tag(c, tplName, display.TagProps{Size: theme.Small}).Shrink(1)
				if started := formatWfStartTime(r.StartedAt); started != "" {
					ui.Text(c, started).Font("monospace").FontSize(10).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
				}
				if dur := formatWfRunDuration(r); dur != "" {
					ui.Text(c, dur).Font("monospace").FontSize(10).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
				}
				ui.Spacer(c)
				if r.Cwd != "" {
					ui.Text(c, filepath.Base(r.Cwd)).FontSize(10).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
				}
			})

			// Row 3: progress bar.
			barColor := wfRunBarColor(tk, r.Status, len(approvals) > 0)
			wfProgressBar(c, tk, done, total, 4, barColor)

			// Row 4: step count + current step / branch.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				statusText := wfRunProgressLine(r, done, total, currentTitle, len(approvals))
				textCol := tk.TextDescription
				if needsUser {
					textCol = tk.WarningText
				} else if r.Status == wfengine.RunFailed {
					textCol = tk.ErrorText
				} else if r.Status == wfengine.RunDone {
					textCol = tk.SuccessText
				}
				ui.Text(c, statusText).Grow(1).MinWidth(0).FontSize(11).TextColor(textCol).SingleLine()
				if r.WorktreeRef != "" {
					ui.Icon(c, lucide.GitBranch()).FontSize(10).TextColor(tk.TextTertiary).Shrink(0)
				}
			})
		})
		if bodyBtn.Clicked() {
			m.wfCanvas.selectedRunID = r.ID
			if m.wfCanvas.renamingRunID != r.ID {
				m.wfCanvas.renamingRunID = ""
			}
		}
	})
}

func (m *Model) wfRunDetailPane(c *ui.Context, tk *theme.Tokens) {
	r, ok := m.workflowRunByID(m.wfCanvas.selectedRunID)
	if !ok {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Center().Padding(32).Gap(10).Children(func() {
			ui.Icon(c, lucide.Workflow()).FontSize(32).TextColor(tk.TextTertiary)
			ui.Text(c, locales.WfRunsSelectHint()).FontSize(13).TextColor(tk.TextSecondary)
		})
		return
	}

	done, total, currentTitle := workflowRunProgress(r)
	approvals := m.workflowRunApprovals(r)
	ordered := workflowRunOrderedNodes(r.Graph)
	_, _, tplUpdated := m.latestWorkflowTemplateForRun(r)

	ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Children(func() {
		// Header bar: editable Run/Requirement title, template tag, status badge, elapsed, actions.
		ui.Row(c).Shrink(0).Padding(12, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					if m.wfCanvas.renamingRunID == r.ID {
						inp := field.Input(c.Key(wfRunKey("rename-inp:"+r.ID)), &m.wfCanvas.renameRunText, field.InputProps{
							Size:        theme.Small,
							Placeholder: locales.WfRunsRenamePlaceholder(),
						}).Width(260).Label(locales.WfRunsRename())
						if inp.Submitted() {
							m.renameWorkflowRun(r.ID, m.wfCanvas.renameRunText)
						}
						if action.Button(c.Key(wfRunKey("rename-save:"+r.ID)), locales.WfCanvasSave(), action.ButtonProps{
							Size:    theme.Small,
							Variant: action.Primary,
						}).Shrink(0).Clicked() {
							m.renameWorkflowRun(r.ID, m.wfCanvas.renameRunText)
						}
						if action.Button(c.Key(wfRunKey("rename-cancel:"+r.ID)), locales.WfCanvasCancelConnect(), action.ButtonProps{
							Size: theme.Small,
						}).Shrink(0).Clicked() {
							m.wfCanvas.renamingRunID = ""
						}
					} else {
						ui.Text(c, r.DisplayTitle()).FontSize(15).FontWeight(600).TextColor(tk.Text).SingleLine()
						if action.ActionIcon(c.Key(wfRunKey("rename-btn:"+r.ID)), lucide.Pencil(), small(locales.WfRunsRename())).Label(locales.WfRunsRename()).Clicked() {
							m.wfCanvas.renamingRunID = r.ID
							m.wfCanvas.renameRunText = r.DisplayTitle()
						}
					}
					if tplName := strings.TrimSpace(r.WorkflowName); tplName != "" {
						display.Tag(c, tplName, display.TagProps{Size: theme.Small}).Shrink(0)
					}
					if tplUpdated {
						display.Tag(c, locales.WfRunsTemplateUpdatedTag(), display.TagProps{
							Size:  theme.Small,
							Color: display.TagWarning,
						}).Shrink(0)
					}
					tagLabel, tagColor := wfRunStatusTag(r.Status, len(approvals) > 0)
					display.Tag(c, tagLabel, display.TagProps{Size: theme.Small, Color: tagColor}).Shrink(0)
					display.Tag(c, locales.WfCanvasProgress(strconv.Itoa(done), strconv.Itoa(total)), display.TagProps{
						Size: theme.Small,
					}).Shrink(0)
					if started := formatWfStartTime(r.StartedAt); started != "" {
						ui.Text(c, started).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine()
					}
					ui.Text(c, formatWfRunDuration(r)).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine()
				})
				ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
					if r.Cwd != "" {
						ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, lucide.Folder()).FontSize(11).TextColor(tk.TextTertiary)
							ui.Text(c, filepath.Base(r.Cwd)).FontSize(11).TextColor(tk.TextDescription).SingleLine()
						})
					}
					if r.WorktreeRef != "" {
						ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, lucide.GitBranch()).FontSize(11).TextColor(tk.TextTertiary)
							ui.Text(c, r.WorktreeRef).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
						})
					}
					if usage, cost := m.workflowRunUsage(r); usage.Tokens() > 0 {
						costText := compactCount(usage.Tokens()) + " tok"
						if cost > 0 {
							costText += " · " + agent.FormatCostUSD(cost)
						}
						ui.Text(c, costText).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine()
					}
					if r.PRURL != "" {
						prBtn := ui.ButtonBase(c.Key(wfRunKey("pr-link:"+r.ID))).Label(locales.WfRunsOpenPR()).
							Row().Gap(4).Padding(1, 6).Radius(tk.BorderRadiusSM).Background(tk.PrimaryBg).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						prBtn.Children(func() {
							ui.Icon(c, lucide.GitPullRequest()).FontSize(11).TextColor(tk.Primary)
							ui.Text(c, locales.WfRunsOpenPR()).FontSize(10.5).FontWeight(500).TextColor(tk.Primary).SingleLine()
						})
						if prBtn.Clicked() && m.openExternal != nil {
							_ = m.openExternal(r.PRURL)
						}
					}
					if currentTitle != "" && !r.Status.Terminal() {
						ui.Text(c, locales.WfRunsCurrentStep(currentTitle)).FontSize(11).TextColor(tk.Primary).SingleLine()
					}
				})
			})

			ui.Row(c).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
				hasWT := r.WorktreePath != "" || r.WorktreeDir != ""
				if hasWT && m.canInspectWorkflowDiff() {
					if action.Button(c.Key(wfRunKey("diff:"+r.ID)), locales.WfRunsViewDiff(), action.ButtonProps{
						Size: theme.Small,
					}).Shrink(0).Clicked() {
						m.openWorkflowRunDiff(r)
					}
				}
				if hasWT && r.Status.Terminal() && r.PRURL == "" && m.canCreateWorkflowPR() {
					lbl := locales.WfRunsCreatePR()
					disabled := false
					if m.wfCanvas.creatingPRRunID == r.ID {
						lbl = locales.WfRunsCreatingPR()
						disabled = true
					}
					if action.Button(c.Key(wfRunKey("pr:"+r.ID)), lbl, action.ButtonProps{
						Size: theme.Small,
					}).Disabled(disabled).Shrink(0).Clicked() {
						m.createWorkflowRunPR(r)
					}
				}
				if r.Status.Terminal() {
					if action.Button(c.Key(wfRunKey("chat-handoff:"+r.ID)), locales.WfRunsContinueInChat(), action.ButtonProps{
						Size: theme.Small,
					}).Shrink(0).Clicked() {
						m.handoffWorkflowRunToChat(r)
					}
				}
				if hasWT && r.Status.Terminal() && !r.WorktreeMerged && m.canMergeWorkflowRun() {
					lbl := locales.WfRunsMergeToMain()
					disabled := false
					if m.wfCanvas.mergingRunID == r.ID {
						lbl = locales.WfRunsMerging()
						disabled = true
					}
					if action.Button(c.Key(wfRunKey("merge:"+r.ID)), lbl, action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Disabled(disabled).Shrink(0).Clicked() {
						m.mergeWorkflowRun(r)
					}
				} else if r.WorktreeMerged {
					display.Tag(c, locales.WfRunsMergedMainBadge(), display.TagProps{
						Size:  theme.Small,
						Color: display.TagSuccess,
					}).Shrink(0)
				}
				if !r.Status.Terminal() {
					if action.Button(c.Key(wfRunKey("stop:"+r.ID)), locales.WfCanvasStop(), action.ButtonProps{
						Size: theme.Small,
					}).Shrink(0).Clicked() {
						m.stopWorkflowRun(r.ID)
					}
				}
				canRetry := wfRunCanRetryFailed(r) && m.canRetryWorkflowFailed()
				if canRetry {
					if action.Button(c.Key(wfRunKey("retry:"+r.ID)), locales.WfRunsRetryFailed(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Shrink(0).Clicked() {
						if _, _, updated := m.latestWorkflowTemplateForRunFresh(r); updated && m.canSyncTemplateOnRerun() {
							m.openWorkflowRerunModalWithSync(r, "", true)
						} else {
							m.retryWorkflowRunFromFailed(r, "")
						}
					}
				}
				if len(ordered) > 0 && m.canRerunWorkflowFromNode() {
					stageItems := make([]overlay.MenuItem, 0, len(ordered))
					for i, n := range ordered {
						status := wfengine.NodeIdle
						if st := r.Nodes[n.ID]; st != nil {
							status = st.Status
						}
						stLabel, _ := wfNodeStatusTag(status)
						stageItems = append(stageItems, overlay.MenuItem{
							Key:   n.ID,
							Label: fmt.Sprintf("#%d  %s · %s", i+1, n.Title, stLabel),
							Icon:  wfNodeKindIcon(n),
						})
					}
					if m.wfCanvas.rerunMenuRunID != r.ID {
						m.wfCanvas.rerunMenuOpen = false
						m.wfCanvas.rerunMenuRunID = r.ID
					}
					open := m.wfCanvas.rerunMenuOpen
					pickedStage := overlay.DropdownMenu(c.Key(wfRunKey("rerun-stage:"+r.ID)), &open, overlay.DropdownMenuProps{Items: stageItems}, func(el ui.Element) {
						el.Label(locales.WfRunsRerunFromStage()).Row().Shrink(0).Gap(5).Padding(4, 9).
							Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).Background(tk.BgContainer).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Children(func() {
							ui.Icon(c, lucide.RotateCcw()).FontSize(12).TextColor(tk.Primary).Shrink(0)
							ui.Text(c, locales.WfRunsRerunFromStage()).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
							ui.Icon(c, lucide.ChevronDown()).FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
						})
					})
					m.wfCanvas.rerunMenuOpen = open
					if pickedStage != "" {
						m.openWorkflowRerunModal(r, pickedStage)
					}
				}
				rerunVariant := action.Primary
				if canRetry || (hasWT && r.Status.Terminal() && !r.WorktreeMerged && m.canMergeWorkflowRun()) {
					rerunVariant = action.Default
				}
				if action.Button(c.Key(wfRunKey("rerun:"+r.ID)), locales.WfRunsRunAgain(), action.ButtonProps{
					Size:    theme.Small,
					Variant: rerunVariant,
				}).Shrink(0).Clicked() {
					m.rerunWorkflowRun(r)
				}
				if r.Status.Terminal() {
					if action.ActionIcon(c.Key(wfRunKey("del:"+r.ID)), lucide.Trash2(), small(locales.WfRunsDelete())).Label(locales.WfRunsDelete()).Clicked() {
						m.deleteWorkflowRun(r.ID)
					}
				}
			})
		})

		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

		// Scrollable run body: progress overview + pending approvals + pipeline stepper + step cards.
		ui.Scroll(c.Key(wfRunKey("detail-scroll:"+r.ID))).Grow(1).Basis(0).MinHeight(0).Padding(14, 16).Gap(12).Children(func() {
			// Task summary & overall progress bar.
			ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
				Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
				pct := 0
				if total > 0 {
					pct = done * 100 / total
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, locales.WfRunsTaskLabel()).FontSize(11).FontWeight(600).TextColor(tk.TextDescription)
					ui.Spacer(c)
					ui.Text(c, fmt.Sprintf("%d%% (%d/%d)", pct, done, total)).Font("monospace").FontSize(11).TextColor(tk.TextSecondary)
				})
				ui.Text(c, r.Task).FontSize(13).TextColor(tk.Text).Selectable()
				wfProgressBar(c, tk, done, total, 6, wfRunBarColor(tk, r.Status, len(approvals) > 0))
				if r.Error != "" {
					ui.Text(c, r.Error).FontSize(12).TextColor(tk.ErrorText).Selectable()
				}
			})

			// Surface any pending tool approvals from hidden worker sessions right here.
			if len(approvals) > 0 {
				ui.Column(c).Gap(8).Children(func() {
					for _, ap := range approvals {
						ui.Column(c.Key(wfStepKey("ap:" + ap.sessionID + ":" + ap.approval.ID))).Gap(4).Children(func() {
							ui.Text(c, locales.WfRunsApprovalForStep(ap.nodeTitle)).FontSize(12).FontWeight(600).TextColor(tk.WarningText)
							m.approvalCard(c, tk, ap.sessionID, ap.approval)
						})
					}
				})
			}

			// Surface any mid-flight Adaptive Re-plan proposal awaiting human approval.
			if r.PendingReplan != nil {
				m.wfPendingReplanCard(c, tk, r)
			}

			// Surface any human Gate nodes waiting for approval right at the top
			// so users never have to scroll past earlier steps in large graphs.
			for _, n := range ordered {
				if st := r.Nodes[n.ID]; st != nil && st.Status == wfengine.NodeWaitingGate {
					m.wfWaitingGateCard(c, tk, r, n, st)
				}
			}

			// Interactive live 2D DAG flow canvas: clicking any node immediately
			// opens its underlying execution session / command log right below.
			inspectedID := m.wfCanvas.inspectedNode[r.ID]
			if len(ordered) > 0 {
				m.wfRunFlowCanvas(c, tk, r, ordered, inspectedID, tplUpdated)
			}

			// Focused live execution log drawer for the node clicked in the pipeline stepper.
			if inspectedID != "" {
				for _, n := range ordered {
					if n.ID == inspectedID {
						m.wfFocusedNodeLogCard(c, tk, r, n, r.Nodes[n.ID])
						break
					}
				}
			}

			// Step timeline cards: surface any currently running stage(s) first with
			// their live session auto-expanded; keep other stages compact with an
			// on-demand "Expand details" toggle.
			type wfIndexedStep struct {
				idx  int
				node config.WorkflowNode
			}
			var runningSteps, otherSteps []wfIndexedStep
			for i, n := range ordered {
				st := r.Nodes[n.ID]
				if st != nil && st.Status == wfengine.NodeRunning {
					runningSteps = append(runningSteps, wfIndexedStep{idx: i + 1, node: n})
				} else {
					otherSteps = append(otherSteps, wfIndexedStep{idx: i + 1, node: n})
				}
			}
			if len(runningSteps) > 0 {
				ui.Row(c.Key(wfStepKey("live-sec:"+r.ID))).Gap(6).AlignItems(ui.Center).Children(func() {
					spinningStepIcon(c, lucide.LoaderCircle(), 13, tk.Primary)
					ui.Text(c, locales.WfRunsLiveSessionSection()).FontSize(12).FontWeight(600).TextColor(tk.Primary).SingleLine()
				})
				for _, step := range runningSteps {
					st := r.Nodes[step.node.ID]
					m.wfRunStepCard(c, tk, r, step.idx, step.node, st, inspectedID == step.node.ID)
				}
				if len(otherSteps) > 0 {
					ui.Row(c.Key(wfStepKey("other-sec:"+r.ID))).Gap(8).AlignItems(ui.Center).Padding(4, 0, 0, 0).Wrap().Children(func() {
						ui.Text(c, locales.WfRunsOtherStagesSection(strconv.Itoa(len(otherSteps)))).
							FontSize(12).FontWeight(600).TextColor(tk.TextSecondary).SingleLine()
						ui.Text(c, locales.WfRunsOtherStagesHint()).
							FontSize(11).TextColor(tk.TextTertiary).SingleLine()
					})
					for _, step := range otherSteps {
						st := r.Nodes[step.node.ID]
						m.wfRunStepCard(c, tk, r, step.idx, step.node, st, inspectedID == step.node.ID)
					}
				}
			} else {
				for i, n := range ordered {
					st := r.Nodes[n.ID]
					m.wfRunStepCard(c, tk, r, i+1, n, st, inspectedID == n.ID)
				}
			}
		})
	})
}

func (m *Model) toggleWorkflowInspectedNode(runID, nodeID string) {
	if m.wfCanvas.inspectedNode == nil {
		m.wfCanvas.inspectedNode = map[string]string{}
	}
	if m.wfCanvas.inspectedNode[runID] == nodeID {
		delete(m.wfCanvas.inspectedNode, runID)
	} else {
		m.wfCanvas.inspectedNode[runID] = nodeID
	}
}

func (m *Model) wfReplanNotePtr(runID string) *string {
	if m.wfCanvas.replanNotes == nil {
		m.wfCanvas.replanNotes = map[string]*string{}
	}
	if ptr, ok := m.wfCanvas.replanNotes[runID]; ok {
		return ptr
	}
	s := ""
	m.wfCanvas.replanNotes[runID] = &s
	return &s
}

func (m *Model) approveWorkflowRunReplan(runID string) {
	if m.settings.hooks == nil || m.settings.hooks.WorkflowsRun.ApproveReplan == nil {
		return
	}
	note := strings.TrimSpace(*m.wfReplanNotePtr(runID))
	rec, err := m.settings.hooks.WorkflowsRun.ApproveReplan(runID, note)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	delete(m.wfCanvas.replanNotes, runID)
	m.upsertWorkflowRun(rec)
	m.toast(feedback.ToastProps{Title: locales.WfRunsReplanAppliedToast(), Type: feedback.ToastSuccess})
}

func (m *Model) dismissWorkflowRunReplan(runID string) {
	if m.settings.hooks == nil || m.settings.hooks.WorkflowsRun.DismissReplan == nil {
		return
	}
	rec, err := m.settings.hooks.WorkflowsRun.DismissReplan(runID)
	if err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	delete(m.wfCanvas.replanNotes, runID)
	m.upsertWorkflowRun(rec)
	m.toast(feedback.ToastProps{Title: locales.WfRunsReplanDismissedToast(), Type: feedback.ToastInfo})
}

func (m *Model) wfPendingReplanCard(c *ui.Context, tk *theme.Tokens, r wfengine.RunRecord) {
	pr := r.PendingReplan
	if pr == nil {
		return
	}
	ui.Column(c.Key(wfStepKey("replan-banner:"+r.ID))).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
		Background(tk.WarningBg).Border(1, tk.WarningBorder).Children(func() {
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Sparkles()).FontSize(14).TextColor(tk.WarningText).Shrink(0)
			ui.Text(c, locales.WfRunsReplanTitle()).FontSize(13).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0)
			display.Tag(c, localizedReplanAction(pr.Action), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
		})
		if strings.TrimSpace(pr.Reason) != "" {
			ui.Text(c, pr.Reason).FontSize(12).TextColor(tk.TextSecondary).Selectable()
		}
		if len(pr.NewTitles) > 0 {
			ui.Column(c).Gap(3).Children(func() {
				ui.Text(c, locales.WfRunsReplanNewSteps()).FontSize(11).FontWeight(600).TextColor(tk.TextSecondary)
				ui.Row(c).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
					for _, t := range pr.NewTitles {
						display.Tag(c, t, display.TagProps{Size: theme.Small, Color: display.TagProcessing})
					}
				})
			})
		}
		if len(pr.Questions) > 0 {
			ui.Column(c).Gap(3).Children(func() {
				ui.Text(c, locales.WfRunsReplanQuestions()).FontSize(11).FontWeight(600).TextColor(tk.WarningText)
				for _, q := range pr.Questions {
					ui.Text(c, "• "+q).FontSize(11.5).TextColor(tk.Text)
				}
			})
		}
		notePtr := m.wfReplanNotePtr(r.ID)
		field.TextArea(c.Key(wfStepKey("replan-note:"+r.ID)), notePtr, field.TextAreaProps{
			Placeholder: locales.WfRunsReplanNotePlaceholder(),
		}).Height(54)
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			if action.Button(c.Key(wfStepKey("replan-apply:"+r.ID)), locales.WfRunsReplanApply(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Disabled(m.settings.hooks == nil || m.settings.hooks.WorkflowsRun.ApproveReplan == nil).Clicked() {
				m.approveWorkflowRunReplan(r.ID)
			}
			if action.Button(c.Key(wfStepKey("replan-dismiss:"+r.ID)), locales.WfRunsReplanDismiss(), action.ButtonProps{
				Size: theme.Small,
			}).Disabled(m.settings.hooks == nil || m.settings.hooks.WorkflowsRun.DismissReplan == nil).Clicked() {
				m.dismissWorkflowRunReplan(r.ID)
			}
		})
	})
}

func (m *Model) wfWaitingGateCard(c *ui.Context, tk *theme.Tokens, r wfengine.RunRecord, n config.WorkflowNode, st *wfengine.NodeState) {
	ui.Column(c.Key(wfStepKey("gate-banner:"+r.ID+":"+n.ID))).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).
		Background(tk.WarningBg).Border(1, tk.WarningBorder).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.ShieldCheck()).FontSize(14).TextColor(tk.WarningText).Shrink(0)
			ui.Text(c, n.Title).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(0)
			tag, tagColor := wfRunStatusTag(wfengine.RunWaitingGate, false)
			display.Tag(c, tag, display.TagProps{Size: theme.Small, Color: tagColor}).Shrink(0)
		})
		if st != nil && strings.TrimSpace(st.Output) != "" {
			ui.Scroll(c.Key(wfStepKey("gate-out:"+r.ID+":"+n.ID))).MaxHeight(120).Padding(8, 10).Radius(tk.BorderRadiusSM).
				Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
				ui.Text(c, st.Output).FontSize(12).TextColor(tk.TextSecondary).Selectable()
			})
		}
		notePtr := m.wfGateNotePtr(r.ID, n.ID)
		field.TextArea(c.Key(wfStepKey("gate-note:"+r.ID+":"+n.ID)), notePtr, field.TextAreaProps{
			Placeholder: locales.WfCanvasGateNote(),
		}).Height(54)
		ui.Row(c).Gap(8).Children(func() {
			if action.Button(c.Key(wfStepKey("gate-ok:"+r.ID+":"+n.ID)), locales.WfCanvasGateApprove(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Clicked() {
				m.approveWorkflowRunGate(r.ID, n.ID)
			}
		})
	})
}

func (m *Model) wfStepDetailOpen(runID, nodeID string, status wfengine.NodeStatus) bool {
	key := runID + "\x00" + nodeID
	if open, set := m.wfCanvas.expandedStepLogs[key]; set {
		return open
	}
	return status == wfengine.NodeRunning
}

func (m *Model) toggleWfStepDetail(runID, nodeID string, status wfengine.NodeStatus) {
	if m.wfCanvas.expandedStepLogs == nil {
		m.wfCanvas.expandedStepLogs = map[string]bool{}
	}
	key := runID + "\x00" + nodeID
	cur := m.wfStepDetailOpen(runID, nodeID, status)
	m.wfCanvas.expandedStepLogs[key] = !cur
}

func (m *Model) wfStepLogScrollState(runID, nodeID string, followBottom bool) *ui.ScrollState {
	if m.wfCanvas.stepLogScroll == nil {
		m.wfCanvas.stepLogScroll = map[string]*ui.ScrollState{}
	}
	key := runID + "\x00" + nodeID
	ss, ok := m.wfCanvas.stepLogScroll[key]
	if !ok {
		ss = &ui.ScrollState{}
		if followBottom {
			ss.Y = math.MaxFloat32
		}
		m.wfCanvas.stepLogScroll[key] = ss
		return ss
	}
	if followBottom && ss.Y >= ss.MaxY-4 {
		ss.Y = math.MaxFloat32
	}
	return ss
}

func (m *Model) wfFocusedNodeLogCard(c *ui.Context, tk *theme.Tokens, r wfengine.RunRecord, n config.WorkflowNode, st *wfengine.NodeState) {
	ui.Column(c.Key(wfStepKey("focus-log:"+r.ID+":"+n.ID))).Padding(12, 14).Gap(8).Radius(tk.BorderRadius).
		Background(tk.BgContainerSecondary).Border(1, tk.Primary).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.SquareTerminal()).FontSize(14).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.WfRunsNodeLogTitle(n.Title)).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(0)
			if m.canRerunWorkflowFromNode() {
				if action.Button(c.Key(wfStepKey("focus-rerun:"+r.ID+":"+n.ID)), locales.WfRunsRerunFromNode(), action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.WfRunsRerunFromNode() + " focused " + n.Title).Shrink(0).Clicked() {
					m.openWorkflowRerunModal(r, n.ID)
				}
			}
			if st != nil && st.SessionID != "" {
				if action.Button(c.Key(wfStepKey("focus-open:"+r.ID+":"+n.ID)), locales.WfRunsInspectSession(), action.ButtonProps{
					Size: theme.Small,
				}).Shrink(0).Clicked() {
					m.openWorkflowNodeSession(st.SessionID)
				}
			}
			if action.ActionIcon(c.Key(wfStepKey("focus-close:"+r.ID+":"+n.ID)), lucide.X(), small(locales.ChangesClose())).Label(locales.ChangesClose()).Clicked() {
				delete(m.wfCanvas.inspectedNode, r.ID)
			}
		})
		m.wfRenderNodeLogBody(c, tk, r, n, st, "focus", st != nil && st.Status == wfengine.NodeRunning)
	})
}

func (m *Model) wfRenderNodeLogBody(c *ui.Context, tk *theme.Tokens, r wfengine.RunRecord, n config.WorkflowNode, st *wfengine.NodeState, scope string, prominent bool) (renderedLiveSession bool) {
	if st == nil || st.Status == wfengine.NodeIdle {
		ui.Text(c, locales.WfRunsLogNotStarted()).FontSize(12).TextColor(tk.TextDescription)
		return false
	}

	// Agent node: stream live entries directly from the underlying hidden worker session.
	if n.Kind == config.NodeAgent {
		if st.SessionID != "" {
			if s, ok := m.session(st.SessionID); ok {
				maxH := float32(280)
				if prominent {
					maxH = 420
				}
				ui.Column(c).Gap(6).Children(func() {
					// Compact session metadata strip.
					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						providerAvatar(c, tk, s.Provider, s.Status, 15)
						ui.Text(c, providerName(s.Provider)).FontSize(11).FontWeight(500).TextColor(tk.TextSecondary)
						if s.Model != "" {
							ui.Text(c, s.Model).Font("monospace").FontSize(11).TextColor(tk.TextTertiary)
						}
						ui.Text(c, locales.WfRunsLogEntries(strconv.Itoa(len(s.Items)))).FontSize(11).TextColor(tk.TextTertiary)
					})
					if len(s.Items) == 0 && s.Live == nil {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(8, 10).Radius(tk.BorderRadiusSM).
							Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
							spinningStepIcon(c, lucide.LoaderCircle(), 12, tk.Primary)
							ui.Text(c, locales.WfRunsLogWaiting()).FontSize(12).TextColor(tk.TextDescription)
						})
						return
					}
					scrollEl := ui.Scroll(c.Key(wfStepKey(fmt.Sprintf("log-scroll:%s:%s:%s:%s", scope, r.ID, n.ID, st.SessionID)))).MaxHeight(maxH).
						Padding(8, 10).Gap(6).Radius(tk.BorderRadiusSM).
						Background(tk.BgContainer).Border(1, tk.BorderSecondary)
					if scope == "card" {
						scrollEl.TrackScroll(m.wfStepLogScrollState(r.ID, n.ID, st.Status == wfengine.NodeRunning))
					}
					scrollEl.Children(func() {
						for idx, it := range s.Items {
							m.wfLogItemRow(c, tk, fmt.Sprintf("%s:%s:%s:%s:%d", scope, r.ID, n.ID, st.SessionID, idx), it, false, prominent)
						}
						if s.Live != nil {
							m.wfLogItemRow(c, tk, fmt.Sprintf("%s:%s:%s:%s:live", scope, r.ID, n.ID, st.SessionID), *s.Live, true, prominent)
						}
					})
				})
				return true
			}
		}
		// Fallback when the worker session is no longer loaded in memory (e.g. historical run).
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, locales.WfRunsLogArchivedFallback()).FontSize(11).TextColor(tk.TextTertiary)
			txt := strings.TrimSpace(st.Output)
			if txt == "" {
				txt = strings.TrimSpace(st.ErrText)
			}
			if txt == "" {
				txt = locales.WfRunsLogEmpty()
			}
			ui.Scroll(c).MaxHeight(220).Padding(8, 10).Radius(tk.BorderRadiusSM).
				Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
				ui.Text(c, txt).FontSize(12).TextColor(tk.TextSecondary).Selectable()
			})
		})
		return false
	}

	// Shell node: command + stdout/stderr + exit code.
	if n.Kind == config.NodeShell {
		ui.Column(c).Gap(6).Children(func() {
			if cmd := strings.TrimSpace(n.Command); cmd != "" {
				ui.Text(c, "$ "+cmd).Font("monospace").FontSize(11).TextColor(tk.Text).Selectable()
			}
			out := strings.TrimSpace(st.Output)
			if errTxt := strings.TrimSpace(st.ErrText); errTxt != "" && !strings.Contains(out, errTxt) {
				if out != "" {
					out += "\n" + errTxt
				} else {
					out = errTxt
				}
			}
			if out == "" {
				out = locales.WfRunsLogEmpty()
			}
			ui.Scroll(c.Key(wfStepKey(fmt.Sprintf("log-shell:%s:%s:%s:%d", scope, r.ID, n.ID, st.Attempts)))).MaxHeight(220).Padding(8, 10).Radius(tk.BorderRadiusSM).
				Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
				ui.Text(c, out).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).Selectable()
			})
		})
		return false
	}

	// Input / Gate node fallback.
	out := strings.TrimSpace(st.Output)
	if out == "" {
		out = locales.WfRunsLogEmpty()
	}
	ui.Scroll(c).MaxHeight(200).Padding(8, 10).Radius(tk.BorderRadiusSM).
		Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		ui.Text(c, out).FontSize(12).TextColor(tk.TextSecondary).Selectable()
	})
	return false
}

func (m *Model) wfLogItemRow(c *ui.Context, tk *theme.Tokens, key string, it agent.Item, live, prominent bool) {
	var badge string
	badgeCol := display.TagColor("")
	switch it.Kind {
	case agent.ItemUser:
		badge = locales.WfRunsLogBadgePrompt()
	case agent.ItemThinking:
		badge = locales.WfRunsLogBadgeThinking()
	case agent.ItemTool:
		badge = locales.WfRunsLogBadgeTool()
		if it.Failed {
			badgeCol = display.TagError
		} else {
			badgeCol = display.TagProcessing
		}
	case agent.ItemAgent:
		badge = locales.WfRunsLogBadgeReply()
		badgeCol = display.TagSuccess
	case agent.ItemNote:
		badge = locales.WfRunsLogBadgeNote()
		badgeCol = display.TagWarning
	}
	if live {
		badgeCol = display.TagProcessing
	}

	ui.Column(c.Key(wfStepKey("log-item:"+key))).Gap(3).Padding(6, 8).Radius(tk.BorderRadiusSM).
		Background(tk.BgContainerSecondary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			display.Tag(c, badge, display.TagProps{Size: theme.Small, Color: badgeCol}).Shrink(0)
			if live {
				spinningStepIcon(c, lucide.LoaderCircle(), 11, tk.Primary)
			}
			if title := strings.TrimSpace(it.Title); title != "" {
				ui.Text(c, title).Font("monospace").FontSize(11).FontWeight(500).TextColor(tk.Text).SingleLine().Grow(1).MinWidth(0)
			}
		})
		if body := strings.TrimSpace(it.Text); body != "" {
			limit := 420
			switch it.Kind {
			case agent.ItemUser:
				limit = 200
			case agent.ItemThinking:
				limit = 240
			case agent.ItemAgent:
				if prominent {
					limit = 2400
				} else {
					limit = 1200
				}
			}
			runes := []rune(body)
			if len(runes) > limit {
				if live {
					body = "…" + strings.TrimSpace(string(runes[len(runes)-limit:]))
				} else {
					body = strings.TrimSpace(string(runes[:limit])) + "…"
				}
			}
			txtCol := tk.TextSecondary
			if it.Failed {
				txtCol = tk.ErrorText
			} else if it.Kind == agent.ItemAgent {
				txtCol = tk.Text
			}
			if it.Kind == agent.ItemTool {
				ui.Text(c, body).Font("monospace").FontSize(11).TextColor(txtCol).Selectable()
			} else {
				ui.Text(c, body).FontSize(11.5).TextColor(txtCol).Selectable()
			}
		}
	})
}

func (m *Model) wfRunStepCard(c *ui.Context, tk *theme.Tokens, r wfengine.RunRecord, idx int, n config.WorkflowNode, st *wfengine.NodeState, isFocused bool) {
	status := wfengine.NodeIdle
	if st != nil {
		status = st.Status
	}
	detailOpen := st != nil && status != wfengine.NodeIdle && m.wfStepDetailOpen(r.ID, n.ID, status)
	borderCol := tk.BorderSecondary
	bgCol := tk.BgContainer
	switch status {
	case wfengine.NodeRunning:
		borderCol = tk.Primary
	case wfengine.NodeWaitingGate:
		borderCol = tk.WarningBorder
		bgCol = tk.WarningBg
	case wfengine.NodeFailed:
		borderCol = tk.ErrorBorder
	}

	padV := float32(9)
	if detailOpen || status == wfengine.NodeRunning {
		padV = 12
	}
	ui.Column(c.Key(wfStepKey(r.ID+":"+n.ID))).Padding(padV, 14).Gap(8).Radius(tk.BorderRadius).
		Border(1, borderCol).Background(bgCol).Children(func() {
		// Step header.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			m.wfNodeStateIcon(c, tk, status, 14)
			ui.Text(c, fmt.Sprintf("#%d  %s", idx, n.Title)).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine().Shrink(1).MinWidth(0)
			display.Tag(c, wfNodeKindBadge(n), display.TagProps{Size: theme.Small}).Shrink(0)
			if st != nil && st.Attempts > 1 {
				display.Tag(c, locales.WfRunsAttempt(strconv.Itoa(st.Attempts)), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
			}
			tagLabel, tagColor := wfNodeStatusTag(status)
			display.Tag(c, tagLabel, display.TagProps{Size: theme.Small, Color: tagColor}).Shrink(0)
			if st != nil && st.WorktreePath != "" {
				if st.WorktreeMerged {
					display.Tag(c, locales.WfRunsNodeMerged(strconv.Itoa(st.WorktreeMergeFiles)), display.TagProps{
						Size:  theme.Small,
						Color: display.TagSuccess,
					}).Shrink(0)
				} else if st.WorktreeMergeErr != "" {
					display.Tag(c, locales.WfRunsNodeMergeConflict(), display.TagProps{
						Size:  theme.Small,
						Color: display.TagWarning,
					}).Shrink(0)
				} else if st.WorktreeRef != "" {
					display.Tag(c, st.WorktreeRef, display.TagProps{Size: theme.Small}).Shrink(0)
				}
			}
			ui.Spacer(c)
			if st != nil && !st.StartedAt.IsZero() {
				ui.Text(c, formatWfNodeDuration(st)).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
			}
			if st != nil && status != wfengine.NodeIdle {
				detailBtnLbl := locales.WfRunsExpandDetails()
				if detailOpen {
					detailBtnLbl = locales.WfRunsCollapseDetails()
				}
				if action.Button(c.Key(wfStepKey("log-btn:"+r.ID+":"+n.ID)), detailBtnLbl, action.ButtonProps{
					Size: theme.Small,
				}).Label(detailBtnLbl + " " + n.Title).Shrink(0).Clicked() {
					m.toggleWfStepDetail(r.ID, n.ID, status)
				}
			}
			if m.canRerunWorkflowFromNode() {
				if action.Button(c.Key(wfStepKey("card-rerun:"+r.ID+":"+n.ID)), locales.WfRunsRerunFromNode(), action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.WfRunsRerunFromNode() + " " + n.Title).Shrink(0).Clicked() {
					m.openWorkflowRerunModal(r, n.ID)
				}
			}
			if st != nil && st.SessionID != "" {
				if action.Button(c.Key(wfStepKey("sess:"+r.ID+":"+n.ID)), locales.WfRunsInspectSession(), action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.WfRunsInspectSession() + " " + n.Title).Shrink(0).Clicked() {
					m.openWorkflowNodeSession(st.SessionID)
				}
			}
		})

		// Compact collapsed view for non-running (or manually collapsed) stages.
		if !detailOpen {
			if status == wfengine.NodeRunning && st != nil && st.SessionID != "" {
				if s, ok := m.session(st.SessionID); ok {
					if hint := wfSessionLiveHint(s); hint != "" {
						ui.Text(c, hint).FontSize(12).TextColor(tk.TextSecondary).MaxLines(2)
					}
				}
			} else if status == wfengine.NodeWaitingGate && st != nil && strings.TrimSpace(st.Output) != "" {
				ui.Text(c, strings.TrimSpace(st.Output)).FontSize(12).TextColor(tk.TextSecondary).MaxLines(2)
			} else if status == wfengine.NodeFailed && st != nil {
				if st.HasExit && st.ExitCode != 0 {
					ui.Text(c, fmt.Sprintf("exit %d", st.ExitCode)).Font("monospace").FontSize(11).TextColor(tk.ErrorText)
				}
				if strings.TrimSpace(st.ErrText) != "" {
					ui.Text(c, st.ErrText).FontSize(12).TextColor(tk.ErrorText).MaxLines(2)
				}
			}
			return
		}

		// Expanded stage details: live session transcript / shell output + stage deliverable.
		renderedLiveSession := false
		if !isFocused {
			renderedLiveSession = m.wfRenderNodeLogBody(c, tk, r, n, st, "card", status == wfengine.NodeRunning)
		}

		// Shell exit code / error text.
		if st != nil && st.HasExit && st.ExitCode != 0 {
			ui.Text(c, fmt.Sprintf("exit %d", st.ExitCode)).Font("monospace").FontSize(11).TextColor(tk.ErrorText)
		}
		if st != nil && strings.TrimSpace(st.ErrText) != "" {
			ui.Text(c, st.ErrText).FontSize(12).TextColor(tk.ErrorText).Selectable()
		}

		// Step deliverable output (shown separately when the live session transcript
		// was rendered above so there is no duplicate text for archived/shell/input steps).
		if renderedLiveSession && st != nil && strings.TrimSpace(st.Output) != "" && status != wfengine.NodeIdle {
			out := strings.TrimSpace(st.Output)
			key := r.ID + "\x00" + n.ID
			expanded := m.wfCanvas.expandedOutputs[key]
			runes := []rune(out)
			truncated := len(runes) > 420 && !expanded
			shown := out
			if truncated {
				shown = strings.TrimSpace(string(runes[:420])) + "…"
			}
			ui.Column(c).Padding(8, 10).Gap(6).Radius(tk.BorderRadiusSM).
				Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
				ui.Text(c, locales.WfRunsStageOutputLabel()).FontSize(11).FontWeight(600).TextColor(tk.TextDescription)
				if expanded {
					ui.Scroll(c).MaxHeight(260).Children(func() {
						ui.Text(c, shown).FontSize(12).TextColor(tk.TextSecondary).Selectable()
					})
				} else {
					ui.Text(c, shown).FontSize(12).TextColor(tk.TextSecondary).Selectable()
				}
				if len(runes) > 420 {
					lbl := locales.WfRunsShowFullOutput()
					if expanded {
						lbl = locales.ToolCollapse()
					}
					if action.Button(c.Key(wfStepKey("toggle:"+key)), lbl, action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
						if m.wfCanvas.expandedOutputs == nil {
							m.wfCanvas.expandedOutputs = map[string]bool{}
						}
						m.wfCanvas.expandedOutputs[key] = !expanded
					}
				}
			})
		}
	})
}

func (m *Model) wfGateNotePtr(runID, nodeID string) *string {
	if m.wfCanvas.gateNotes == nil {
		m.wfCanvas.gateNotes = map[string]*string{}
	}
	key := runID + "\x00" + nodeID
	ptr := m.wfCanvas.gateNotes[key]
	if ptr == nil {
		s := ""
		ptr = &s
		m.wfCanvas.gateNotes[key] = ptr
	}
	return ptr
}

func (m *Model) approveWorkflowRunGate(runID, nodeID string) {
	if m.settings.hooks == nil || m.settings.hooks.WorkflowsRun.ApproveGate == nil {
		return
	}
	note := strings.TrimSpace(*m.wfGateNotePtr(runID, nodeID))
	if err := m.settings.hooks.WorkflowsRun.ApproveGate(runID, nodeID, note); err != nil {
		m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
		return
	}
	*m.wfGateNotePtr(runID, nodeID) = ""
	m.syncWorkflowRuns()
}

func (m *Model) stopWorkflowRun(runID string) {
	if m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Stop != nil {
		m.settings.hooks.WorkflowsRun.Stop(runID)
		// Reflect stopped state immediately even if List is not wired or engine
		// publishes asynchronously.
		for i := range m.wfCanvas.runs {
			if m.wfCanvas.runs[i].ID == runID && !m.wfCanvas.runs[i].Status.Terminal() {
				m.wfCanvas.runs[i].Status = wfengine.RunStopped
				if m.wfCanvas.runs[i].FinishedAt.IsZero() {
					m.wfCanvas.runs[i].FinishedAt = time.Now()
				}
				break
			}
		}
		m.syncWorkflowRuns()
		m.toast(feedback.ToastProps{Title: locales.WfRunsStoppedToast(), Type: feedback.ToastInfo})
	}
}

func (m *Model) deleteWorkflowRun(runID string) {
	delFn := func(string) error { return nil }
	if m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Delete != nil {
		delFn = m.settings.hooks.WorkflowsRun.Delete
	}
	finish := func(err error) {
		if err != nil {
			m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
			return
		}
		m.wfCanvas.runs = slices.DeleteFunc(m.wfCanvas.runs, func(r wfengine.RunRecord) bool {
			return r.ID == runID
		})
		m.pruneWorkflowRunState(runID)
		m.wfCanvas.confirmClearHistory = false
		if m.wfCanvas.rerunRunID == runID {
			m.wfCanvas.rerunOpen = false
			m.wfCanvas.rerunRunID = ""
		}
		if m.wfCanvas.selectedRunID == runID {
			m.wfCanvas.selectedRunID = ""
		}
		m.toast(feedback.ToastProps{Title: locales.WfRunsDeletedToast(), Type: feedback.ToastInfo})
	}
	if m.post == nil || m.background == nil {
		finish(delFn(runID))
		return
	}
	post := m.post
	m.background(func() {
		err := delFn(runID)
		post(func() { finish(err) })
	})
}

func (m *Model) clearFinishedWorkflowRuns() {
	m.wfCanvas.confirmClearHistory = false
	var clearFn func() (int, error)
	if m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.ClearFinished != nil {
		clearFn = m.settings.hooks.WorkflowsRun.ClearFinished
	} else {
		var ids []string
		for _, r := range m.wfCanvas.runs {
			if r.Status.Terminal() {
				ids = append(ids, r.ID)
			}
		}
		var delFn func(string) error
		if m.settings.hooks != nil {
			delFn = m.settings.hooks.WorkflowsRun.Delete
		}
		clearFn = func() (int, error) {
			removed := 0
			for _, id := range ids {
				if delFn != nil {
					if err := delFn(id); err != nil {
						return removed, err
					}
				}
				removed++
			}
			return removed, nil
		}
	}
	finish := func(removed int, err error) {
		if err != nil {
			m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
			return
		}
		m.wfCanvas.runs = slices.DeleteFunc(m.wfCanvas.runs, func(r wfengine.RunRecord) bool {
			if r.Status.Terminal() {
				m.pruneWorkflowRunState(r.ID)
				if m.wfCanvas.rerunRunID == r.ID {
					m.wfCanvas.rerunOpen = false
					m.wfCanvas.rerunRunID = ""
				}
				if m.wfCanvas.selectedRunID == r.ID {
					m.wfCanvas.selectedRunID = ""
				}
				return true
			}
			return false
		})
		if removed > 0 {
			m.toast(feedback.ToastProps{Title: locales.WfRunsClearedHistoryToast(strconv.Itoa(removed)), Type: feedback.ToastSuccess})
		}
	}
	if m.post == nil || m.background == nil {
		n, err := clearFn()
		finish(n, err)
		return
	}
	post := m.post
	m.background(func() {
		n, err := clearFn()
		post(func() { finish(n, err) })
	})
}

func (m *Model) canRetryWorkflowFailed() bool {
	return m.canRerunWorkflowFromNode()
}

func (m *Model) canRerunWorkflowFromNode() bool {
	return m.settings.hooks != nil && (m.settings.hooks.WorkflowsRun.RerunFromNode != nil || m.settings.hooks.WorkflowsRun.RetryFailed != nil)
}

func (m *Model) canSyncTemplateOnRerun() bool {
	return m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.RerunFromNode != nil
}

func wfRunCanRetryFailed(r wfengine.RunRecord) bool {
	if r.Status != wfengine.RunFailed && r.Status != wfengine.RunStopped {
		return false
	}
	for _, n := range r.Graph.Nodes {
		st := r.Nodes[n.ID]
		if st == nil || st.Status != wfengine.NodeDone {
			return true
		}
	}
	return false
}

func (m *Model) retryWorkflowRunFromFailed(r wfengine.RunRecord, fromNodeID string) {
	m.executeWorkflowRerun(r, fromNodeID, "")
}

func (m *Model) executeWorkflowRerun(r wfengine.RunRecord, fromNodeID, note string) {
	m.executeWorkflowRerunWithGraph(r, fromNodeID, note, nil)
}

func (m *Model) executeWorkflowRerunWithGraph(r wfengine.RunRecord, fromNodeID, note string, graphOverride *config.WorkflowGraph) {
	if !m.canRerunWorkflowFromNode() || m.wfCanvas.rerunningRunID != "" {
		return
	}
	if m.wfCanvas.runsUnsub == nil {
		m.initWorkflowRuns()
	}
	var envVars []string
	if r.Cwd != "" {
		if env, ok := m.environmentFor(filepath.Clean(r.Cwd)); ok {
			envVars = env.EnvList()
		}
	}
	fromNodeID = strings.TrimSpace(fromNodeID)
	note = strings.TrimSpace(note)
	var overrideClone *config.WorkflowGraph
	targetGraph := r.Graph
	if graphOverride != nil {
		cp := graphOverride.Clone()
		overrideClone = &cp
		targetGraph = cp
	}
	plan, _ := wfengine.PlanRerunWithGraph(r, fromNodeID, overrideClone)

	rerunFn := m.settings.hooks.WorkflowsRun.RerunFromNode
	retryFn := m.settings.hooks.WorkflowsRun.RetryFailed
	runID := r.ID
	req := wfengine.RerunRequest{
		RunID:      runID,
		FromNodeID: fromNodeID,
		Note:       note,
		Env:        envVars,
		Graph:      overrideClone,
	}
	invoke := func() (wfengine.RunRecord, error) {
		if rerunFn != nil {
			return rerunFn(context.Background(), req)
		}
		return retryFn(context.Background(), runID, fromNodeID, envVars)
	}

	stepTitle := fromNodeID
	for _, n := range targetGraph.Nodes {
		if n.ID == fromNodeID && strings.TrimSpace(n.Title) != "" {
			stepTitle = n.Title
			break
		}
	}

	prevNodes := r.Graph.Nodes
	m.wfCanvas.rerunningRunID = runID
	finish := func(rec wfengine.RunRecord, err error) {
		if m.wfCanvas.rerunningRunID == runID {
			m.wfCanvas.rerunningRunID = ""
		}
		if err != nil {
			m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
			return
		}
		if m.wfCanvas.rerunRunID == runID {
			m.wfCanvas.rerunOpen = false
			m.wfCanvas.rerunNote = ""
			m.wfCanvas.rerunUseLatest = false
		}
		m.upsertWorkflowRun(rec)
		m.wfCanvas.selectedRunID = rec.ID
		m.wfCanvas.confirmClearHistory = false
		// If the user retried from the "Finished" filter, switch back to "All" so
		// the in-place resumed run stays visible in the left Runs list.
		if m.wfCanvas.runsFilter == wfFilterFinished {
			m.wfCanvas.runsFilter = wfFilterAll
		}
		// Clear stale per-node UI state for reset or removed nodes and re-enable
		// live flow auto-follow on the resumed run.
		newNodeIDs := make(map[string]bool, len(rec.Graph.Nodes))
		for _, n := range rec.Graph.Nodes {
			newNodeIDs[n.ID] = true
			st := rec.Nodes[n.ID]
			if plan.ResetIDs[n.ID] || st == nil || st.Status != wfengine.NodeDone {
				key := rec.ID + "\x00" + n.ID
				delete(m.wfCanvas.gateNotes, key)
				delete(m.wfCanvas.expandedOutputs, key)
				delete(m.wfCanvas.expandedStepLogs, key)
				delete(m.wfCanvas.stepLogScroll, key)
			}
		}
		for _, n := range prevNodes {
			if !newNodeIDs[n.ID] {
				key := rec.ID + "\x00" + n.ID
				delete(m.wfCanvas.gateNotes, key)
				delete(m.wfCanvas.expandedOutputs, key)
				delete(m.wfCanvas.expandedStepLogs, key)
				delete(m.wfCanvas.stepLogScroll, key)
			}
		}
		if insp := m.wfCanvas.inspectedNode[rec.ID]; insp != "" && !newNodeIDs[insp] {
			delete(m.wfCanvas.inspectedNode, rec.ID)
		}
		delete(m.wfCanvas.runPanManual, rec.ID)
		if m.wfCanvas.diffOpen && m.wfCanvas.diffRunID == rec.ID {
			m.wfCanvas.diffOpen = false
		}
		m.Refresh()
		name := strings.TrimSpace(rec.WorkflowName)
		if name == "" {
			name = locales.WfCanvasTitle()
		}
		if fromNodeID != "" {
			m.toast(feedback.ToastProps{Title: locales.WfRunsRerunFromStageToast(name, stepTitle), Type: feedback.ToastSuccess})
		} else {
			m.toast(feedback.ToastProps{Title: locales.WfRunsRetryStartedToast(name), Type: feedback.ToastSuccess})
		}
	}

	if m.background == nil || m.post == nil {
		rec, err := invoke()
		finish(rec, err)
		return
	}
	post := m.post
	m.background(func() {
		rec, err := invoke()
		post(func() { finish(rec, err) })
	})
}

func (m *Model) rerunWorkflowRun(r wfengine.RunRecord) {
	if !m.hasHeadlessWorkflowEngine() {
		return
	}
	graph := r.Graph
	worktree := r.Graph.Worktree || r.WorktreeDir != ""
	customGraph := isDynamicWorkflowRun(r)
	if !customGraph {
		if latest, found, _ := m.latestWorkflowTemplateForRunFresh(r); found {
			graph = latest
			perRunOverride := !r.Graph.Worktree && r.WorktreeDir != ""
			worktree = latest.Worktree || perRunOverride
		}
	}
	rec, err := m.startWorkflowRunWithDossier(graph, r.Cwd, r.Title, r.Task, worktree, "rerun", r.DossierID, customGraph)
	if err == nil {
		name := strings.TrimSpace(rec.WorkflowName)
		if name == "" {
			name = locales.WfCanvasTitle()
		}
		m.toast(feedback.ToastProps{Title: locales.WfRunsRerunToast(name), Type: feedback.ToastSuccess})
	}
}

func (m *Model) workflowRunApprovals(r wfengine.RunRecord) []wfRunApproval {
	nodeTitles := make(map[string]string, len(r.Graph.Nodes))
	for _, n := range r.Graph.Nodes {
		nodeTitles[n.ID] = n.Title
	}
	sessionNode := map[string]string{}
	for nid, st := range r.Nodes {
		if st != nil && st.SessionID != "" {
			sessionNode[st.SessionID] = nid
		}
	}
	var out []wfRunApproval
	for _, s := range m.sessions {
		if len(s.Approvals) == 0 {
			continue
		}
		nid, linked := sessionNode[s.ID]
		if !linked && s.WorkflowRunID != r.ID {
			continue
		}
		if nid == "" {
			nid = s.WorkflowNodeID
		}
		title := nodeTitles[nid]
		if title == "" {
			title = sessionTitle(s)
		}
		for _, ap := range s.Approvals {
			out = append(out, wfRunApproval{
				nodeID:    nid,
				nodeTitle: title,
				sessionID: s.ID,
				approval:  ap,
			})
		}
	}
	return out
}

func workflowRunProgress(r wfengine.RunRecord) (done, total int, currentTitle string) {
	ordered := workflowRunOrderedNodes(r.Graph)
	total = len(ordered)
	var runningTitle, failedTitle string
	for _, n := range ordered {
		st := r.Nodes[n.ID]
		if st == nil {
			continue
		}
		switch st.Status {
		case wfengine.NodeDone:
			done++
		case wfengine.NodeWaitingGate:
			if currentTitle == "" {
				currentTitle = n.Title
			}
		case wfengine.NodeRunning:
			if runningTitle == "" {
				runningTitle = n.Title
			}
		case wfengine.NodeFailed:
			if failedTitle == "" {
				failedTitle = n.Title
			}
		}
	}
	if currentTitle == "" {
		currentTitle = runningTitle
	}
	if currentTitle == "" && r.Status == wfengine.RunFailed {
		currentTitle = failedTitle
	}
	return done, total, currentTitle
}

func workflowRunOrderedNodes(g config.WorkflowGraph) []config.WorkflowNode {
	if len(g.Nodes) <= 1 {
		return slices.Clone(g.Nodes)
	}
	byID := make(map[string]config.WorkflowNode, len(g.Nodes))
	idxOf := make(map[string]int, len(g.Nodes))
	inDeg := make(map[string]int, len(g.Nodes))
	adj := make(map[string][]string, len(g.Nodes))
	for i, n := range g.Nodes {
		byID[n.ID] = n
		idxOf[n.ID] = i
		inDeg[n.ID] = 0
	}
	for _, e := range g.Edges {
		if e.Loop {
			continue
		}
		if _, ok := byID[e.From]; !ok {
			continue
		}
		if _, ok := byID[e.To]; !ok {
			continue
		}
		adj[e.From] = append(adj[e.From], e.To)
		inDeg[e.To]++
	}
	var ready []string
	for _, n := range g.Nodes {
		if inDeg[n.ID] == 0 {
			ready = append(ready, n.ID)
		}
	}
	out := make([]config.WorkflowNode, 0, len(g.Nodes))
	visited := make(map[string]bool, len(g.Nodes))
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		if visited[id] {
			continue
		}
		visited[id] = true
		out = append(out, byID[id])
		for _, nxt := range adj[id] {
			inDeg[nxt]--
			if inDeg[nxt] == 0 {
				ready = append(ready, nxt)
			}
		}
		slices.SortFunc(ready, func(a, b string) int { return idxOf[a] - idxOf[b] })
	}
	for _, n := range g.Nodes {
		if !visited[n.ID] {
			out = append(out, n)
		}
	}
	return out
}

func wfSessionLiveHint(s agent.Snapshot) string {
	if len(s.Approvals) > 0 {
		return locales.StatusWaiting() + ": " + s.Approvals[0].Title
	}
	if s.Live != nil {
		if title := strings.TrimSpace(s.Live.Title); title != "" {
			return title
		}
		if txt := strings.TrimSpace(s.Live.Text); txt != "" {
			runes := []rune(strings.ReplaceAll(txt, "\n", " "))
			if len(runes) > 120 {
				return string(runes[:120]) + "…"
			}
			return string(runes)
		}
	}
	if len(s.Items) > 0 {
		last := s.Items[len(s.Items)-1]
		if title := strings.TrimSpace(last.Title); title != "" {
			return title
		}
	}
	return locales.WfCanvasStatusRunning()
}

func wfNodeKindBadge(n config.WorkflowNode) string {
	switch n.Kind {
	case config.NodeInput:
		return locales.WfCanvasNodeInput()
	case config.NodeShell:
		return locales.WfCanvasNodeShell()
	case config.NodeGate:
		return locales.WfCanvasNodeGate()
	case config.NodeAgent:
		if n.Provider != "" {
			return providerName(agent.Provider(n.Provider))
		}
		return locales.WfCanvasNodeAgent()
	default:
		return n.Kind
	}
}

func wfNodeStatusTag(st wfengine.NodeStatus) (string, display.TagColor) {
	switch st {
	case wfengine.NodeRunning:
		return locales.WfCanvasStatusRunning(), display.TagProcessing
	case wfengine.NodeWaitingGate:
		return locales.WfCanvasStatusWaiting(), display.TagWarning
	case wfengine.NodeDone:
		return locales.WfCanvasStatusDone(), display.TagSuccess
	case wfengine.NodeFailed:
		return locales.WfCanvasStatusFailed(), display.TagError
	case wfengine.NodeSkipped:
		return locales.WfCanvasStatusSkipped(), ""
	default:
		return locales.WfCanvasStatusIdle(), ""
	}
}

func wfRunStatusTag(st wfengine.RunStatus, hasApprovals bool) (string, display.TagColor) {
	if hasApprovals {
		return locales.StatusWaiting(), display.TagWarning
	}
	switch st {
	case wfengine.RunRunning, wfengine.RunPending:
		return locales.WfCanvasStatusRunning(), display.TagProcessing
	case wfengine.RunWaitingGate:
		return locales.WfCanvasStatusWaiting(), display.TagWarning
	case wfengine.RunDone:
		return locales.WfCanvasStatusDone(), display.TagSuccess
	case wfengine.RunFailed:
		return locales.WfCanvasStatusFailed(), display.TagError
	case wfengine.RunStopped:
		return locales.WfRunsStatusStopped(), ""
	default:
		return locales.WfCanvasStatusIdle(), ""
	}
}

func wfProgressBar(c *ui.Context, tk *theme.Tokens, done, total int, height float32, fill ui.Color) {
	radius := height / 2
	ui.Row(c).Height(height).Radius(radius).Background(tk.FillTertiary).Clip().Children(func() {
		if total <= 0 || done <= 0 {
			return
		}
		if done >= total {
			ui.Box(c).Grow(1).Basis(0).Height(height).Radius(radius).Background(fill)
			return
		}
		ui.Box(c).Grow(float32(done)).Basis(0).Height(height).Radius(radius).Background(fill)
		ui.Box(c).Grow(float32(total - done)).Basis(0).Height(height)
	})
}

func wfRunBarColor(tk *theme.Tokens, st wfengine.RunStatus, hasApprovals bool) ui.Color {
	if hasApprovals || st == wfengine.RunWaitingGate {
		return tk.WarningText
	}
	switch st {
	case wfengine.RunDone:
		return tk.SuccessText
	case wfengine.RunFailed:
		return tk.ErrorText
	case wfengine.RunStopped:
		return tk.TextTertiary
	default:
		return tk.Primary
	}
}

func wfRunProgressLine(r wfengine.RunRecord, done, total int, currentTitle string, approvalCount int) string {
	if approvalCount > 0 {
		return locales.WfRunsWaitingApproval(strconv.Itoa(approvalCount))
	}
	if r.Status == wfengine.RunWaitingGate && currentTitle != "" {
		return locales.WfRunsWaitingGateStep(currentTitle)
	}
	if !r.Status.Terminal() && currentTitle != "" {
		return fmt.Sprintf("%d/%d · %s", done, total, currentTitle)
	}
	tag, _ := wfRunStatusTag(r.Status, false)
	return fmt.Sprintf("%s · %d/%d", tag, done, total)
}

func (m *Model) wfRunStatusIcon(c *ui.Context, tk *theme.Tokens, st wfengine.RunStatus, hasApprovals bool, size float32) {
	if hasApprovals || st == wfengine.RunWaitingGate {
		ui.Icon(c, lucide.ShieldCheck()).FontSize(size).TextColor(tk.WarningText).Shrink(0)
		return
	}
	switch st {
	case wfengine.RunRunning, wfengine.RunPending:
		spinningStepIcon(c, lucide.LoaderCircle(), size, tk.Primary)
	case wfengine.RunDone:
		ui.Icon(c, lucide.CircleCheck()).FontSize(size).TextColor(tk.SuccessText).Shrink(0)
	case wfengine.RunFailed:
		ui.Icon(c, lucide.CircleX()).FontSize(size).TextColor(tk.ErrorText).Shrink(0)
	case wfengine.RunStopped:
		ui.Icon(c, lucide.Square()).FontSize(size).TextColor(tk.TextTertiary).Shrink(0)
	default:
		ui.Icon(c, lucide.Circle()).FontSize(size).TextColor(tk.TextTertiary).Shrink(0)
	}
}

func (m *Model) wfNodeStateIcon(c *ui.Context, tk *theme.Tokens, st wfengine.NodeStatus, size float32) {
	switch st {
	case wfengine.NodeRunning:
		spinningStepIcon(c, lucide.LoaderCircle(), size, tk.Primary)
	case wfengine.NodeWaitingGate:
		ui.Icon(c, lucide.ShieldCheck()).FontSize(size).TextColor(tk.WarningText).Shrink(0)
	case wfengine.NodeDone:
		ui.Icon(c, lucide.CircleCheck()).FontSize(size).TextColor(tk.SuccessText).Shrink(0)
	case wfengine.NodeFailed:
		ui.Icon(c, lucide.CircleX()).FontSize(size).TextColor(tk.ErrorText).Shrink(0)
	default:
		ui.Icon(c, lucide.Circle()).FontSize(size).TextColor(tk.TextTertiary).Shrink(0)
	}
}

func (m *Model) renameWorkflowRun(runID, title string) {
	clean := strings.TrimSpace(strings.ReplaceAll(title, "\n", " "))
	if clean == "" {
		m.wfCanvas.renamingRunID = ""
		return
	}
	if m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.Rename != nil {
		rec, err := m.settings.hooks.WorkflowsRun.Rename(runID, clean)
		if err != nil {
			m.toast(feedback.ToastProps{Title: err.Error(), Type: feedback.ToastError})
			return
		}
		m.upsertWorkflowRun(rec)
	} else {
		for i := range m.wfCanvas.runs {
			if m.wfCanvas.runs[i].ID == runID {
				m.wfCanvas.runs[i].Title = clean
				break
			}
		}
	}
	m.wfCanvas.renamingRunID = ""
	m.toast(feedback.ToastProps{Title: locales.WfRunsRenamedToast(clean), Type: feedback.ToastSuccess})
}

func formatWfStartTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	lt := t.Local()
	now := time.Now()
	if lt.Year() == now.Year() && lt.YearDay() == now.YearDay() {
		return lt.Format("15:04")
	}
	return lt.Format("01-02 15:04")
}

func formatWfRunDuration(r wfengine.RunRecord) string {
	if r.StartedAt.IsZero() {
		return ""
	}
	end := r.FinishedAt
	if end.IsZero() {
		end = time.Now()
	}
	return formatShortDuration(end.Sub(r.StartedAt))
}

func formatWfNodeDuration(st *wfengine.NodeState) string {
	if st == nil || st.StartedAt.IsZero() {
		return ""
	}
	end := st.FinishedAt
	if end.IsZero() {
		end = time.Now()
	}
	return formatShortDuration(end.Sub(st.StartedAt))
}

func formatShortDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	m := sec / 60
	s := sec % 60
	if m < 60 {
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

// openWorkflowNodeSession opens a workflow node's underlying session,
// transparently restoring it if the run auto-archived its worker sessions on completion.
func (m *Model) openWorkflowNodeSession(sessionID string) {
	if sessionID == "" {
		return
	}
	if _, ok := m.session(sessionID); ok {
		m.OpenSession(sessionID)
		return
	}
	if !inSnapshotList(m.core.ArchivedSessions(), sessionID) {
		m.OpenSession(sessionID)
		return
	}
	finish := func(err error) {
		if err != nil && !errors.Is(err, app.ErrWorktreeNotRestored) {
			m.toast(feedback.ToastProps{Title: locales.SettingsRestoreFailed(), Type: feedback.ToastError})
			return
		}
		m.Refresh()
		m.OpenSession(sessionID)
	}
	if m.post == nil || m.background == nil {
		finish(m.core.Unarchive(sessionID))
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		err := core.Unarchive(sessionID)
		m.toMain(post, func() { finish(err) })
	})
}

// workflowRunUsage computes the combined token usage and estimated USD cost of
// a workflow run, incorporating live session snapshots for in-progress nodes.
func (m *Model) workflowRunUsage(r wfengine.RunRecord) (agent.Usage, float64) {
	var total agent.Usage
	var cost float64
	for _, st := range r.Nodes {
		if st == nil {
			continue
		}
		u := st.Usage
		c := st.CostUSD
		if st.SessionID != "" {
			if s, ok := m.session(st.SessionID); ok && s.Usage.Tokens() > u.Tokens() {
				u = s.Usage
				c = agent.EstimateCostUSD(s.Provider, s.Model, s.Usage)
			}
		}
		total = total.Plus(u)
		cost += c
	}
	return total, cost
}

// handoffWorkflowRunToChat opens a fresh direct chat session pointing at the
// run's worktree (if unmerged) or project folder, pre-filling the composer with
// a structured summary of the workflow run so the user can continue seamlessly.
func (m *Model) handoffWorkflowRunToChat(r wfengine.RunRecord) {
	cwd := strings.TrimSpace(r.Cwd)
	if !r.WorktreeMerged {
		if wt := strings.TrimSpace(r.WorktreeDir); wt != "" {
			cwd = wt
		} else if wt := strings.TrimSpace(r.WorktreePath); wt != "" {
			cwd = wt
		}
	}
	if cwd == "" {
		cwd = m.home
	}
	p := agent.Claude
	if ps := m.core.Providers(); len(ps) > 0 {
		p = ps[0]
	}
	envVars, _ := m.projectAndAccountEnv(cwd, p)
	req := app.NewSessionRequest{
		Provider:   p,
		Cwd:        cwd,
		Model:      m.defaultModelIn(p, cwd),
		Permission: m.defaultPermissionIn(p, cwd),
		Env:        envVars,
	}
	draftText := buildWorkflowRunSummary(r) + "\n---\n" + locales.WfRunsHandoffPrompt()
	finish := func(id string, err error) {
		if err != nil {
			m.toast(feedback.ToastProps{Title: locales.NewSessionFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		_ = m.core.Rename(id, r.DisplayTitle())
		m.Refresh()
		m.OpenSession(id)
		*m.draft(id) = draftText
		m.focusComposer = true
	}
	if m.post == nil || m.background == nil {
		id, err := m.core.NewSession(req)
		finish(id, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		id, err := core.NewSession(req)
		m.toMain(post, func() { finish(id, err) })
	})
}
