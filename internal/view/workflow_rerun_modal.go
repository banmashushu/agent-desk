package view

import (
	"fmt"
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
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

type wfRerunKey string

// openWorkflowRerunModal opens the in-place rerun-from-stage confirmation dialog
// for r starting at nodeID (falling back to the first failed/incomplete stage
// or first node when nodeID is empty). When r's template has been updated on
// disk and still contains nodeID (or nodeID is empty), syncing to the latest
// template is pre-selected so the user can review or toggle it before starting.
func (m *Model) openWorkflowRerunModal(r wfengine.RunRecord, nodeID string) {
	useLatest := false
	if latest, found, updated := m.latestWorkflowTemplateForRunFresh(r); found && updated && m.canSyncTemplateOnRerun() {
		chosen := strings.TrimSpace(nodeID)
		if chosen == "" {
			useLatest = true
		} else {
			for _, n := range latest.Nodes {
				if n.ID == chosen {
					useLatest = true
					break
				}
			}
		}
	}
	m.openWorkflowRerunModalWithSync(r, nodeID, useLatest)
}

func (m *Model) openWorkflowRerunModalWithSync(r wfengine.RunRecord, nodeID string, useLatest bool) {
	if !m.canRerunWorkflowFromNode() {
		return
	}
	graph := r.Graph
	if useLatest {
		if latest, found, updated := m.latestWorkflowTemplateForRunFresh(r); found && updated && m.canSyncTemplateOnRerun() {
			graph = latest
		} else {
			useLatest = false
		}
	}
	ordered := workflowRunOrderedNodes(graph)
	if len(ordered) == 0 {
		return
	}
	chosen := pickRerunDefaultNode(r, ordered, nodeID, graph)
	m.wfCanvas.rerunRunID = r.ID
	m.wfCanvas.rerunNodeID = chosen
	m.wfCanvas.rerunNote = ""
	m.wfCanvas.rerunNodeMenuOpen = false
	m.wfCanvas.rerunUseLatest = useLatest
	m.wfCanvas.rerunOpen = true
}

func pickRerunDefaultNode(r wfengine.RunRecord, ordered []config.WorkflowNode, preferredID string, targetGraph config.WorkflowGraph) string {
	if len(ordered) == 0 {
		return ""
	}
	chosen := strings.TrimSpace(preferredID)
	if chosen != "" {
		for _, n := range ordered {
			if n.ID == chosen {
				return chosen
			}
		}
	}
	if r.Status == wfengine.RunDone {
		// 1. Prefer newly added or non-terminal stages when syncing an updated template.
		for _, n := range ordered {
			if st := r.Nodes[n.ID]; st == nil || !st.Status.Terminal() {
				return n.ID
			}
		}
		// 2. Otherwise prefer the first previously executed stage whose definition or
		//    incoming edges changed in targetGraph; never fall through to an untaken
		//    conditional NodeSkipped branch (e.g. dev-loop's Fix node).
		changedIDs := wfengine.ChangedNodeIDs(r.Graph, targetGraph)
		for _, n := range ordered {
			if st := r.Nodes[n.ID]; st != nil && st.Status == wfengine.NodeDone && changedIDs[n.ID] {
				return n.ID
			}
		}
		return ordered[0].ID
	}
	// On failed/active runs, prefer failed/running/waiting/new nodes over untaken
	// conditional NodeSkipped branches before falling back to any non-done stage.
	for _, n := range ordered {
		if st := r.Nodes[n.ID]; st == nil || (st.Status != wfengine.NodeDone && st.Status != wfengine.NodeSkipped) {
			return n.ID
		}
	}
	for _, n := range ordered {
		if st := r.Nodes[n.ID]; st == nil || st.Status != wfengine.NodeDone {
			return n.ID
		}
	}
	return ordered[0].ID
}

func (m *Model) wfRerunModal(c *ui.Context, tk *theme.Tokens) {
	if !m.wfCanvas.rerunOpen {
		closedDialog(c, &m.wfCanvas.rerunOpen)
		return
	}
	r, ok := m.workflowRunByID(m.wfCanvas.rerunRunID)
	if !ok {
		m.wfCanvas.rerunOpen = false
		closedDialog(c, &m.wfCanvas.rerunOpen)
		return
	}

	latestTpl, hasLatestTpl, tplUpdated := m.latestWorkflowTemplateForRun(r)
	canSyncLatest := hasLatestTpl && tplUpdated && m.canSyncTemplateOnRerun()
	if !canSyncLatest {
		m.wfCanvas.rerunUseLatest = false
	}

	activeGraph := r.Graph
	var overrideGraph *config.WorkflowGraph
	if canSyncLatest && m.wfCanvas.rerunUseLatest {
		activeGraph = latestTpl
		cp := latestTpl.Clone()
		overrideGraph = &cp
	}

	ordered := workflowRunOrderedNodes(activeGraph)
	if len(ordered) == 0 {
		m.wfCanvas.rerunOpen = false
		closedDialog(c, &m.wfCanvas.rerunOpen)
		return
	}

	var chosenNode config.WorkflowNode
	chosenIdx := -1
	for i, n := range ordered {
		if n.ID == m.wfCanvas.rerunNodeID {
			chosenNode = n
			chosenIdx = i
			break
		}
	}
	if chosenIdx < 0 {
		fallbackID := pickRerunDefaultNode(r, ordered, "", activeGraph)
		for i, n := range ordered {
			if n.ID == fallbackID {
				chosenNode = n
				chosenIdx = i
				break
			}
		}
		if chosenIdx < 0 {
			chosenNode = ordered[0]
			chosenIdx = 0
		}
		m.wfCanvas.rerunNodeID = chosenNode.ID
	}

	plan, planErr := wfengine.PlanRerunWithGraph(r, chosenNode.ID, overrideGraph)
	busy := m.wfCanvas.rerunningRunID != ""

	feedback.Modal(c, &m.wfCanvas.rerunOpen, feedback.ModalProps{
		Title:    locales.WfRerunModalTitle(r.DisplayTitle()),
		Width:    580,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			// Same-run explanation strip (+ worktree branch badge when isolated).
			ui.Row(c).Padding(8, 10).Gap(8).Radius(tk.BorderRadiusSM).
				Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, lucide.RotateCcw()).FontSize(13).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, locales.WfRerunSameRunHint()).Grow(1).MinWidth(0).FontSize(11.5).TextColor(tk.TextSecondary)
				if r.WorktreeRef != "" {
					display.Tag(c, r.WorktreeRef, display.TagProps{Size: theme.Small}).Shrink(0)
				}
			})

			// Optional sync to updated workflow template when the template changed after this run started.
			if canSyncLatest {
				syncBg := tk.BgContainerSecondary
				syncBorder := tk.BorderSecondary
				if m.wfCanvas.rerunUseLatest {
					syncBg = tk.WarningBg
					syncBorder = tk.WarningBorder
				}
				ui.Column(c.Key(wfRerunKey("sync-box:"+r.ID))).Padding(8, 10).Gap(4).Radius(tk.BorderRadiusSM).
					Background(syncBg).Border(1, syncBorder).Children(func() {
					choice.Checkbox(c.Key(wfRerunKey("sync-latest:"+r.ID)), &m.wfCanvas.rerunUseLatest, locales.WfRerunUseLatestTemplate(), choice.CheckboxProps{})
					ui.Text(c, locales.WfRerunUseLatestHint()).FontSize(11).TextColor(tk.TextDescription)
					if overrideGraph != nil && planErr == nil && len(plan.RemovedTitles) > 0 {
						ui.Text(c, locales.WfRerunRemovedStagesHint(strings.Join(plan.RemovedTitles, ", "))).
							FontSize(11).TextColor(tk.WarningText)
					}
				})
			}

			// Starting stage selector (allows switching stage live while previewing impact).
			ui.Column(c).Gap(5).Children(func() {
				ui.Text(c, locales.WfRerunStartStageLabel()).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary)
				items := make([]overlay.MenuItem, 0, len(ordered))
				for i, n := range ordered {
					status := wfengine.NodeIdle
					if st := r.Nodes[n.ID]; st != nil {
						status = st.Status
					}
					stLabel, _ := wfNodeStatusTag(status)
					if overrideGraph != nil && planErr == nil && plan.AddedIDs[n.ID] {
						stLabel = locales.WfRerunAddedBadge()
					}
					items = append(items, overlay.MenuItem{
						Key:   n.ID,
						Label: fmt.Sprintf("#%d  %s · %s", i+1, n.Title, stLabel),
						Icon:  wfNodeKindIcon(n),
					})
				}
				chosenStatus := wfengine.NodeIdle
				if st := r.Nodes[chosenNode.ID]; st != nil {
					chosenStatus = st.Status
				}
				chosenTag, chosenTagCol := wfNodeStatusTag(chosenStatus)
				if overrideGraph != nil && planErr == nil && plan.AddedIDs[chosenNode.ID] {
					chosenTag = locales.WfRerunAddedBadge()
					chosenTagCol = display.TagWarning
				}

				open := m.wfCanvas.rerunNodeMenuOpen
				stageKey := fmt.Sprintf("stage:%s:%t", r.ID, overrideGraph != nil)
				picked := overlay.DropdownMenu(c.Key(wfRerunKey(stageKey)), &open, overlay.DropdownMenuProps{Items: items}, func(el ui.Element) {
					el.Label(locales.WfRerunStartStageLabel()).Row().Gap(8).Padding(7, 10).Radius(tk.BorderRadiusSM).
						Border(1, tk.BorderSecondary).Background(tk.BgContainer).AlignItems(ui.Center).Cursor(ui.CursorPointer).Children(func() {
						ui.Icon(c, wfNodeKindIcon(chosenNode)).FontSize(13).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, fmt.Sprintf("#%d  %s", chosenIdx+1, chosenNode.Title)).Grow(1).MinWidth(0).
							FontSize(13).FontWeight(500).TextColor(tk.Text).SingleLine()
						display.Tag(c, chosenTag, display.TagProps{Size: theme.Small, Color: chosenTagCol}).Shrink(0)
						ui.Icon(c, lucide.ChevronDown()).FontSize(13).TextColor(tk.TextTertiary).Shrink(0)
					})
				})
				m.wfCanvas.rerunNodeMenuOpen = open
				if picked != "" && picked != m.wfCanvas.rerunNodeID {
					m.wfCanvas.rerunNodeID = picked
				}
			})

			// Active-run warning banner when interrupting an in-progress or gate-waiting run.
			if planErr == nil && plan.InterruptActive {
				ui.Row(c).Padding(8, 10).Gap(8).Radius(tk.BorderRadiusSM).
					Background(tk.WarningBg).Border(1, tk.WarningBorder).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, lucide.TriangleAlert()).FontSize(14).TextColor(tk.WarningText).Shrink(0)
					ui.Text(c, locales.WfRerunActiveWarning()).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.WarningText)
				})
			}

			if planErr != nil {
				ui.Text(c, planErr.Error()).FontSize(12).TextColor(tk.ErrorText)
			} else {
				// 1. Preserved / unchanged upstream & untouched terminal stages.
				ui.Column(c).Gap(6).Padding(9, 11).Radius(tk.BorderRadiusSM).
					Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
					ui.Text(c, locales.WfRerunPreservedLabel()).FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary)
					type keptItem struct {
						idx    int
						node   config.WorkflowNode
						done   bool
						status wfengine.NodeStatus
					}
					var keptNodes []keptItem
					for i, n := range ordered {
						if plan.ResetIDs[n.ID] || plan.LoopPendingIDs[n.ID] {
							continue
						}
						st := wfengine.NodeIdle
						if ns := r.Nodes[n.ID]; ns != nil {
							st = ns.Status
						}
						keptNodes = append(keptNodes, keptItem{
							idx:    i + 1,
							node:   n,
							done:   plan.PreservedIDs[n.ID],
							status: st,
						})
					}
					if len(keptNodes) == 0 {
						ui.Text(c, locales.WfRerunPreservedEmpty()).FontSize(11.5).TextColor(tk.TextTertiary)
					} else {
						ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
							for _, item := range keptNodes {
								if item.done {
									display.Tag(c, fmt.Sprintf("#%d %s", item.idx, item.node.Title), display.TagProps{
										Size:  theme.Small,
										Color: display.TagSuccess,
									}).Shrink(0)
								} else {
									stLabel, _ := wfNodeStatusTag(item.status)
									display.Tag(c, fmt.Sprintf("#%d %s · %s", item.idx, item.node.Title, stLabel), display.TagProps{
										Size: theme.Small,
									}).Shrink(0)
								}
							}
						})
					}
				})

				// 2. Stages that will be reset/re-executed (chosen start, newly added, prerequisites, interrupted siblings, and loop-triggered stages).
				ui.Column(c).Gap(6).Padding(9, 11).Radius(tk.BorderRadiusSM).
					Background(tk.BgContainerSecondary).Border(1, tk.BorderSecondary).Children(func() {
					ui.Text(c, locales.WfRerunResetLabel()).FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary)
					resetListKey := fmt.Sprintf("reset-list:%s:%t:%s", r.ID, overrideGraph != nil, chosenNode.ID)
					ui.Scroll(c.Key(wfRerunKey(resetListKey))).MaxHeight(168).Gap(5).Children(func() {
						for i, n := range ordered {
							if !plan.ResetIDs[n.ID] && !plan.LoopPendingIDs[n.ID] {
								continue
							}
							ui.Row(c.Key(wfRerunKey("reset-row:"+n.ID))).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Icon(c, wfNodeKindIcon(n)).FontSize(12).TextColor(tk.Primary).Shrink(0)
								ui.Text(c, fmt.Sprintf("#%d  %s", i+1, n.Title)).Grow(1).MinWidth(0).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
								display.Tag(c, wfNodeKindBadge(n), display.TagProps{Size: theme.Small}).Shrink(0)
								switch {
								case n.ID == chosenNode.ID:
									display.Tag(c, locales.WfRerunStartBadge(), display.TagProps{
										Size:  theme.Small,
										Color: display.TagProcessing,
									}).Shrink(0)
								case plan.AddedIDs[n.ID]:
									display.Tag(c, locales.WfRerunAddedBadge(), display.TagProps{
										Size:  theme.Small,
										Color: display.TagWarning,
									}).Shrink(0)
								case plan.PrereqIDs[n.ID]:
									display.Tag(c, locales.WfRerunPrereqBadge(), display.TagProps{
										Size:  theme.Small,
										Color: display.TagWarning,
									}).Shrink(0)
								case plan.InterruptedIDs[n.ID]:
									display.Tag(c, locales.WfRerunInterruptedBadge(), display.TagProps{
										Size:  theme.Small,
										Color: display.TagWarning,
									}).Shrink(0)
								case plan.LoopPendingIDs[n.ID]:
									display.Tag(c, locales.WfRerunLoopBadge(), display.TagProps{
										Size:  theme.Small,
										Color: display.TagWarning,
									}).Shrink(0)
								}
							})
						}
					})
					if len(plan.PrereqIDs) > 0 {
						ui.Text(c, locales.WfRerunPrereqHint()).FontSize(11).TextColor(tk.WarningText)
					}
				})
			}

			// Optional rerun guidance note for Agent nodes.
			if chosenNode.Kind == config.NodeAgent {
				ui.Column(c).Gap(5).Children(func() {
					ui.Text(c, locales.WfRerunNoteLabel()).FontSize(12).FontWeight(500).TextColor(tk.TextSecondary)
					field.TextArea(c.Key(wfRerunKey("note:"+r.ID)), &m.wfCanvas.rerunNote, field.TextAreaProps{
						Placeholder: locales.WfRerunNotePlaceholder(),
					}).Height(76).Label(locales.WfRerunNoteLabel())
				})
			}

			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			// Footer actions.
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				if action.Button(c.Key(wfRerunKey("cancel:"+r.ID)), locales.WfCanvasCancelConnect(), action.ButtonProps{
					Size: theme.Small,
				}).Disabled(busy).Clicked() {
					m.wfCanvas.rerunOpen = false
				}
				submitLbl := locales.WfRerunConfirm()
				if busy {
					submitLbl = locales.WfRerunRunning()
				}
				if action.Button(c.Key(wfRerunKey("submit:"+r.ID)), submitLbl, action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Primary,
				}).Disabled(planErr != nil || busy).Clicked() {
					note := ""
					if chosenNode.Kind == config.NodeAgent {
						note = m.wfCanvas.rerunNote
					}
					m.executeWorkflowRerunWithGraph(r, chosenNode.ID, note, overrideGraph)
				}
			})
		})
	})
}

func wfNodeKindIcon(n config.WorkflowNode) *ui.SVG {
	switch n.Kind {
	case config.NodeInput:
		return lucide.FileText()
	case config.NodeShell:
		return lucide.SquareTerminal()
	case config.NodeGate:
		return lucide.ShieldCheck()
	default:
		return lucide.Bot()
	}
}
