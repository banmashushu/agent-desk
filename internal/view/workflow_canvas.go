package view

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

const (
	wfNodeW          float32 = 228
	wfNodeH          float32 = 112
	wfPortY          float32 = 56
	wfInspectorWidth float32 = 340
)

type wfCanvasKey string

// workflowCanvasPage renders the full-workspace 2D GPU-accelerated multi-agent
// workflow editor and live DAG runner.
func (m *Model) workflowCanvasPage(c *ui.Context, tk *theme.Tokens) {
	if m.wfCanvas.tab == wfTabTemplates {
		m.handleWorkflowShortcuts(c)
	}

	ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Padding(0, 8, 8, 0).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinHeight(0).Radius(tk.BorderRadiusLG).
			Background(tk.BgContainer).Border(1, tk.BorderSecondary).Clip().Children(func() {
			m.wfHubHeader(c, tk)
			ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

			if m.wfCanvas.tab == wfTabRuns {
				m.wfRunsView(c, tk)
				return
			}

			m.syncCanvasGraphFromDisk(m.allWorkflowGraphs(m.wfCanvas.cwd))
			m.wfToolbar(c, tk)
			ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

			if m.wfCanvas.diskConflict {
				ui.Row(c).MinHeight(38).Shrink(0).Padding(6, 12).Gap(8).AlignItems(ui.Center).
					Background(tk.WarningBg).Children(func() {
					ui.Icon(c, lucide.TriangleAlert()).FontSize(14).TextColor(tk.WarningText).Shrink(0)
					ui.Text(c, locales.WfCanvasDiskConflictBanner()).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.WarningText)
					if action.Button(c.Key(wfCanvasKey("disk-reload")), locales.WfCanvasReloadDisk(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Shrink(0).Clicked() {
						m.reloadCurrentWorkflowFromDisk()
					}
					if action.Button(c.Key(wfCanvasKey("disk-copy")), locales.WfCanvasSaveCopy(), action.ButtonProps{
						Size: theme.Small,
					}).Shrink(0).Clicked() {
						m.saveCurrentWorkflowAsCopy()
					}
				})
				ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
			}

			if m.wfCanvas.connectingFrom != "" {
				fromTitle := m.wfCanvas.connectingFrom
				if n, _ := m.wfNodeByID(m.wfCanvas.connectingFrom); n != nil {
					fromTitle = n.Title
				}
				ui.Row(c).Height(32).Shrink(0).PaddingX(12).Gap(8).AlignItems(ui.Center).
					Background(tk.PrimaryBg).Children(func() {
					ui.Icon(c, lucide.Cable()).FontSize(13).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, locales.WfCanvasConnecting(fromTitle)).Grow(1).FontSize(12).TextColor(tk.Primary).SingleLine()
					if action.Button(c, locales.WfCanvasCancelConnect(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
						m.wfCanvas.connectingFrom = ""
					}
				})
				ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
			}

			// Main split: 2D GPU node canvas on the left, Node Inspector on the right.
			ui.Row(c).Grow(1).Basis(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				m.wfCanvasViewport(c, tk)
				ui.Box(c).Width(1).Shrink(0).Background(tk.BorderSecondary)
				m.wfInspector(c, tk)
			})
		})
	})
}

func (m *Model) wfToolbar(c *ui.Context, tk *theme.Tokens) {
	// The editing tools wrap onto more lines in a narrow window, so the run
	// controls pinned at the right (Stop above all) never leave the screen.
	ui.Row(c).MinHeight(46).Shrink(0).PaddingX(12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Grow(1).Basis(0).MinWidth(0).PaddingY(7).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Workflow()).FontSize(15).TextColor(tk.Primary).Shrink(0)

			// Template & saved workflows dropdown.
			graphs := m.allWorkflowGraphs(m.wfCanvas.cwd)
			var items []overlay.MenuItem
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
			open := m.wfCanvas.menuOpen
			chosen := overlay.DropdownMenu(c.Key(wfCanvasKey("wf-menu")), &open, overlay.DropdownMenuProps{Items: items}, func(t ui.Element) {
				t.Row().Gap(4).Padding(4, 8).Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).
					Background(tk.FillQuaternary).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Children(func() {
					ui.Text(c, locales.WfCanvasTemplates()).FontSize(12).TextColor(tk.Text).SingleLine()
					ui.Icon(c, lucide.ChevronDown()).FontSize(12).TextColor(tk.TextSecondary)
				})
			})
			m.wfCanvas.menuOpen = open
			if g, ok := graphs.Find(chosen); ok {
				m.loadWorkflowGraph(g)
			}

			// Editable workflow name.
			field.Input(c, &m.wfCanvas.graph.Name, field.InputProps{
				Size:        theme.Small,
				Placeholder: locales.WfCanvasTitle(),
			}).Width(200).Shrink(1).Label(locales.WfCanvasTitle())

			choice.Checkbox(c, &m.wfCanvas.graph.Worktree, locales.WfCanvasWorktree(), choice.CheckboxProps{}).Shrink(0)

			if m.settings.hooks != nil && m.settings.hooks.Workflows != nil {
				if action.ActionIcon(c, lucide.Save(), small(locales.WfCanvasSave())).Label(locales.WfCanvasSave()).Clicked() {
					m.saveCurrentWorkflow()
				}
				if !m.wfCanvas.graph.BuiltIn && !m.wfCanvas.graph.FromProject && m.wfCanvas.graph.ID != "" {
					if action.ActionIcon(c, lucide.Trash2(), small(locales.WfCanvasDelete())).Label(locales.WfCanvasDelete()).Clicked() {
						m.deleteCurrentWorkflow()
					}
				}
			}

			ui.Box(c).Width(1).Height(18).Shrink(0).Background(tk.BorderSecondary)

			// Add node buttons.
			if action.Button(c, locales.WfCanvasAddAgent(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
				m.addWorkflowNode(config.NodeAgent)
			}
			if action.Button(c, locales.WfCanvasAddShell(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
				m.addWorkflowNode(config.NodeShell)
			}
			if action.Button(c, locales.WfCanvasAddGate(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
				m.addWorkflowNode(config.NodeGate)
			}

			ui.Box(c).Width(1).Height(18).Shrink(0).Background(tk.BorderSecondary)

			// Undo, Redo, and Delete Selected controls.
			if action.ActionIcon(c, lucide.Undo2(), small(locales.WfCanvasUndo())).Label(locales.WfCanvasUndo()).Disabled(!m.canWorkflowUndo()).Clicked() {
				m.undoWorkflow()
			}
			if action.ActionIcon(c, lucide.Redo2(), small(locales.WfCanvasRedo())).Label(locales.WfCanvasRedo()).Disabled(!m.canWorkflowRedo()).Clicked() {
				m.redoWorkflow()
			}
			if action.ActionIcon(c, lucide.Trash2(), small(locales.WfCanvasDeleteSelected())).Label(locales.WfCanvasDeleteSelected()).Disabled(!m.canDeleteSelectedWorkflowItem()).Clicked() {
				m.deleteSelectedWorkflowItem()
			}

			ui.Box(c).Width(1).Height(18).Shrink(0).Background(tk.BorderSecondary)

			if action.ActionIcon(c, lucide.LayoutGrid(), small(locales.WfCanvasAutoLayout())).Label(locales.WfCanvasAutoLayout()).Clicked() {
				m.autoLayoutWorkflowCanvas()
			}
			if action.ActionIcon(c, lucide.LocateFixed(), small(locales.WfCanvasResetView())).Label(locales.WfCanvasResetView()).Clicked() {
				m.wfCanvas.panX, m.wfCanvas.panY = 0, 0
			}
		})
		m.wfRunControls(c)
	})
}

func (m *Model) handleWorkflowShortcuts(c *ui.Context) {
	if m.newSession.open || m.inboxOpen || m.palette.open {
		return
	}
	if c.Shortcut(0, ui.KeyEscape) {
		if m.wfCanvas.connectingFrom != "" {
			m.wfCanvas.connectingFrom = ""
			return
		}
		if m.wfCanvas.selectedEdge != "" {
			m.wfCanvas.selectedEdge = ""
			return
		}
	}
	// Never steal Backspace/Delete or Cmd+Z while the user is editing text in the Inspector.
	if c.FocusTakesText() {
		return
	}
	if c.Shortcut(ui.Super|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Ctrl, ui.KeyY) {
		m.redoWorkflow()
		return
	}
	if c.Shortcut(ui.Super, ui.KeyZ) || c.Shortcut(ui.Ctrl, ui.KeyZ) {
		m.undoWorkflow()
		return
	}
	if c.Shortcut(0, ui.KeyBackspace) || c.Shortcut(0, ui.KeyDelete) {
		m.deleteSelectedWorkflowItem()
	}
}

func (m *Model) wfCanvasViewport(c *ui.Context, tk *theme.Tokens) {
	// Snapshot layout geometry for GPU painter callback.
	nodes := make([]config.WorkflowNode, len(m.wfCanvas.graph.Nodes))
	copy(nodes, m.wfCanvas.graph.Nodes)
	edges := make([]config.WorkflowEdge, len(m.wfCanvas.graph.Edges))
	copy(edges, m.wfCanvas.graph.Edges)
	panX, panY := m.wfCanvas.panX, m.wfCanvas.panY
	selectedID := m.wfCanvas.selectedNode
	selectedEdge := m.wfCanvas.selectedEdge
	connectingFrom := m.wfCanvas.connectingFrom
	statuses := make(map[string]wfNodeStatus, len(nodes))
	for _, n := range nodes {
		if rt := m.wfRuntimeOf(n.ID); rt != nil {
			statuses[n.ID] = rt.status
		}
	}

	viewport := ui.Box(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Clip().Background(tk.BgLayout).
		Draw(func(p *ui.Painter, r ui.Rect) {
			drawWorkflowGrid(p, r, panX, panY, tk.BorderSecondary)
			drawWorkflowEdges(p, r, nodes, edges, statuses, panX, panY, selectedID, selectedEdge, connectingFrom, tk)
		})

	viewport.Children(func() {
		// Invisible background drag pan catcher behind all node cards.
		bg := ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Cursor(ui.CursorGrab).Focusable()
		if dx, dy, ok := bg.Dragged(); ok {
			m.wfCanvas.panX += dx
			m.wfCanvas.panY += dy
		}
		if bg.Clicked() {
			bg.Focus()
			m.wfCanvas.selectedEdge = ""
			m.wfCanvas.connectingFrom = ""
		}

		// Interactive edge midpoint handles so users can select or 1-click delete edges right on the canvas.
		byID := make(map[string]config.WorkflowNode, len(nodes))
		for _, n := range nodes {
			byID[n.ID] = n
		}
		var removeEdgeFrom, removeEdgeTo string
		for _, e := range edges {
			from, ok1 := byID[e.From]
			to, ok2 := byID[e.To]
			if !ok1 || !ok2 {
				continue
			}
			mx := (from.X+wfNodeW+to.X)/2 + panX
			my := (from.Y+to.Y)/2 + wfPortY + panY
			ek := wfEdgeKey(e.From, e.To)
			edgeSel := m.wfCanvas.selectedEdge == ek
			pill := ui.ButtonBase(c.Key(wfCanvasKey("emid:" + e.From + ":" + e.To))).
				Label(locales.WfCanvasEdgeRemove() + " " + e.From + " " + e.To).
				Absolute().Left(mx - 10).Top(my - 10).Width(20).Height(20).
				Radius(10).Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable()
			hovered := pill.Hovered()
			if edgeSel || hovered {
				pill.Background(tk.ErrorBg).Border(1, tk.ErrorBorder)
				pill.Children(func() {
					ui.Icon(c, lucide.X()).FontSize(10).TextColor(tk.ErrorText)
				})
			} else {
				pill.Background(tk.BgElevated).Border(1, tk.BorderSecondary).Opacity(0.55)
			}
			if pill.Clicked() {
				pill.Focus()
				if edgeSel {
					removeEdgeFrom, removeEdgeTo = e.From, e.To
				} else {
					m.wfCanvas.selectedEdge = ek
				}
			}
		}

		// Render each node as a draggable card with left input & right output ports.
		var deleteNodeID string
		var anyNodeDragged bool
		for i := range m.wfCanvas.graph.Nodes {
			del, dragged := m.wfNodeCard(c, tk, i)
			if del != "" {
				deleteNodeID = del
			}
			if dragged {
				anyNodeDragged = true
			}
		}
		// Commit drag undo snapshot once the user releases a dragged node.
		if !anyNodeDragged && m.wfCanvas.draggingNode != "" {
			if m.wfCanvas.dragStartSnap != nil {
				m.pushWorkflowUndoSnap(*m.wfCanvas.dragStartSnap)
			}
			m.wfCanvas.draggingNode = ""
			m.wfCanvas.dragStartSnap = nil
		}
		if removeEdgeFrom != "" && removeEdgeTo != "" {
			m.disconnectWorkflowEdge(removeEdgeFrom, removeEdgeTo)
		}
		if deleteNodeID != "" {
			m.deleteWorkflowNode(deleteNodeID)
		}
	})
}

func drawWorkflowGrid(p *ui.Painter, r ui.Rect, panX, panY float32, dotColor ui.Color) {
	const step = float32(24)
	offX := float32(math.Mod(float64(panX), float64(step)))
	if offX < 0 {
		offX += step
	}
	offY := float32(math.Mod(float64(panY), float64(step)))
	if offY < 0 {
		offY += step
	}
	for y := r.Y + offY; y < r.Y+r.H; y += step {
		for x := r.X + offX; x < r.X+r.W; x += step {
			p.Fill(ui.Rect{X: x - 1, Y: y - 1, W: 2, H: 2}, dotColor, 1)
		}
	}
}

func drawWorkflowEdges(
	p *ui.Painter,
	r ui.Rect,
	nodes []config.WorkflowNode,
	edges []config.WorkflowEdge,
	statuses map[string]wfNodeStatus,
	panX, panY float32,
	selectedID, selectedEdge, connectingFrom string,
	tk *theme.Tokens,
) {
	byID := make(map[string]config.WorkflowNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	nowSec := float32(p.Now().UnixMilli()%10000) / 1000.0
	anyAnimated := false

	for _, e := range edges {
		from, ok1 := byID[e.From]
		to, ok2 := byID[e.To]
		if !ok1 || !ok2 {
			continue
		}
		x1 := r.X + from.X + panX + wfNodeW
		y1 := r.Y + from.Y + panY + wfPortY
		x2 := r.X + to.X + panX
		y2 := r.Y + to.Y + panY + wfPortY

		dx := float32(math.Abs(float64(x2-x1))) * 0.45
		if dx < 48 {
			dx = 48
		}
		if dx > 160 {
			dx = 160
		}

		var path ui.Path
		if e.Loop {
			// Draw bounded loop back-edge as a curved arc beneath the nodes.
			arcY := max(y1, y2) + 86
			path.MoveTo(x1, y1).CubeTo(x1+44, arcY, x2-44, arcY, x2, y2)
		} else {
			path.MoveTo(x1, y1).CubeTo(x1+dx, y1, x2-dx, y2, x2, y2)
		}

		fromSt, toSt := statuses[e.From], statuses[e.To]
		color := tk.Border
		width := float32(1.8)
		animated := false
		switch {
		case wfEdgeKey(e.From, e.To) == selectedEdge:
			color = tk.ErrorText
			width = 2.6
		case toSt == wfNodeRunning || fromSt == wfNodeRunning:
			color = tk.Primary
			width = 2.4
			animated = true
		case toSt == wfNodeWaitingGate:
			color = tk.WarningText
			width = 2.2
			animated = true
		case e.Condition == config.EdgeOnFailure:
			color = tk.ErrorText
			width = 2.0
		case e.Condition == config.EdgeOnSuccess:
			color = tk.SuccessText
			width = 2.0
		case e.Loop:
			color = tk.Primary
			width = 2.0
		case fromSt == wfNodeDone && toSt == wfNodeDone:
			color = tk.SuccessText
			width = 2.0
		case e.From == selectedID || e.To == selectedID || e.From == connectingFrom:
			color = tk.Primary
			width = 2.2
		}

		if animated {
			anyAnimated = true
			// Base translucent line + animated flowing dashes.
			p.StrokePath(&path, width, tk.BorderSecondary)
			var dashPath ui.Path
			if e.Loop {
				arcY := max(y1, y2) + 86
				dashPath.MoveTo(x1, y1).CubeTo(x1+44, arcY, x2-44, arcY, x2, y2)
			} else {
				dashPath.MoveTo(x1, y1).CubeTo(x1+dx, y1, x2-dx, y2, x2, y2)
			}
			dashPath.Dash(-nowSec*36, 8, 6)
			p.StrokePath(&dashPath, width, color)
		} else if e.Loop {
			var dashPath ui.Path
			arcY := max(y1, y2) + 86
			dashPath.MoveTo(x1, y1).CubeTo(x1+44, arcY, x2-44, arcY, x2, y2)
			dashPath.Dash(0, 6, 4)
			p.StrokePath(&dashPath, width, color)
		} else {
			p.StrokePath(&path, width, color)
		}

		// Crisp vector arrowhead pointing into the left port of `to`.
		var arrow ui.Path
		arrow.MoveTo(x2-1, y2).
			LineTo(x2-9, y2-4.5).
			LineTo(x2-9, y2+4.5).
			Close()
		p.FillPath(&arrow, color)
	}
	if anyAnimated {
		p.AnimationFrame()
	}
}

func (m *Model) wfNodeCard(c *ui.Context, tk *theme.Tokens, idx int) (deleteID string, dragged bool) {
	n := &m.wfCanvas.graph.Nodes[idx]
	rt := m.wfRuntimeOf(n.ID)
	st := wfNodeIdle
	if rt != nil {
		st = rt.status
	}
	selected := m.wfCanvas.selectedNode == n.ID
	isConnSrc := m.wfCanvas.connectingFrom == n.ID
	canConnectTo := m.wfCanvas.connectingFrom != "" && m.wfCanvas.connectingFrom != n.ID && n.Kind != config.NodeInput

	borderColor := tk.BorderSecondary
	accentColor := tk.Primary
	switch n.Kind {
	case config.NodeInput:
		accentColor = tk.InfoText
	case config.NodeShell:
		accentColor = tk.TextSecondary
	case config.NodeGate:
		accentColor = tk.WarningText
	}
	switch st {
	case wfNodeRunning:
		borderColor = tk.Primary
	case wfNodeWaitingGate:
		borderColor = tk.WarningText
		accentColor = tk.WarningText
	case wfNodeDone:
		accentColor = tk.SuccessText
		borderColor = tk.SuccessBorder
	case wfNodeFailed:
		accentColor = tk.ErrorText
		borderColor = tk.ErrorBorder
	}
	if selected || isConnSrc {
		borderColor = tk.Primary
	}

	left := n.X + m.wfCanvas.panX
	top := n.Y + m.wfCanvas.panY

	card := ui.Box(c.Key(wfCanvasKey("node:"+n.ID))).Absolute().Left(left).Top(top).Width(wfNodeW).Height(wfNodeH).
		Radius(tk.BorderRadiusLG).Border(1.5, borderColor).Background(tk.BgElevated).Cursor(ui.CursorGrab).Focusable()
	cardHovered := card.Hovered()
	if dx, dy, ok := card.Dragged(); ok {
		dragged = true
		if m.wfCanvas.draggingNode != n.ID {
			snap := m.wfCurrentSnapshot()
			m.wfCanvas.draggingNode = n.ID
			m.wfCanvas.dragStartSnap = &snap
		}
		n.X += dx
		n.Y += dy
		m.wfCanvas.selectedNode = n.ID
		m.wfCanvas.selectedEdge = ""
		card.Focus()
	}
	if card.Clicked() {
		m.wfCanvas.selectedNode = n.ID
		m.wfCanvas.selectedEdge = ""
		card.Focus()
	}

	card.Children(func() {
		// Top accent bar.
		ui.Box(c).Height(3).Shrink(0).Background(accentColor).Radius(tk.BorderRadiusLG)

		ui.Column(c).Grow(1).Basis(0).Padding(8, 12).Gap(6).Children(func() {
			// Node header: icon/avatar + title + status tag + quick delete X on hover/selected.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				switch n.Kind {
				case config.NodeInput:
					ui.Icon(c, lucide.Play()).FontSize(14).TextColor(tk.InfoText).Shrink(0)
				case config.NodeShell:
					ui.Icon(c, lucide.SquareTerminal()).FontSize(14).TextColor(tk.TextSecondary).Shrink(0)
				case config.NodeGate:
					ui.Icon(c, lucide.ShieldCheck()).FontSize(14).TextColor(tk.WarningText).Shrink(0)
				default:
					agStatus := agent.StatusIdle
					if st == wfNodeRunning {
						agStatus = agent.StatusWorking
					} else if st == wfNodeDone {
						agStatus = agent.StatusDone
					} else if st == wfNodeFailed {
						agStatus = agent.StatusFailed
					}
					providerAvatar(c, tk, agent.Provider(n.Provider), agStatus, 20)
				}
				ui.Text(c, n.Title).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
				if rt != nil && st != wfNodeIdle {
					label, kind := wfStatusTag(st, rt.hasExit, rt.exitCode)
					display.Tag(c, label, display.TagProps{Size: theme.Small, Color: wfTagColor(kind)}).Shrink(0)
				} else if n.Kind != config.NodeInput && (selected || cardHovered) {
					if action.ActionIcon(c, lucide.X(), small(locales.WfCanvasNodeDelete())).Label(locales.WfCanvasNodeDelete() + " " + n.ID).Clicked() {
						deleteID = n.ID
					}
				}
			})

			// Subtitle / live snippet.
			snippet := wfNodeSnippet(*n, m.wfCanvas.task, rt)
			ui.Text(c, snippet).Grow(1).MinHeight(0).FontSize(11).TextColor(tk.TextDescription).MaxLines(2)

			// Bottom mini badge row.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				switch n.Kind {
				case config.NodeAgent:
					meta := providerName(agent.Provider(n.Provider))
					if mName := strings.TrimSpace(n.Model); mName != "" {
						meta += " · " + mName
					}
					if eff := strings.TrimSpace(n.Effort); eff != "" {
						meta += " (" + eff + ")"
					}
					if n.Permission != "" {
						meta += " · " + n.Permission
					}
					if n.Worktree {
						meta += " · WT"
					}
					ui.Text(c, meta).FontSize(10).TextColor(tk.TextQuaternary).SingleLine()
				case config.NodeShell:
					ui.Text(c, "Shell").Font("monospace").FontSize(10).TextColor(tk.TextQuaternary)
				case config.NodeGate:
					ui.Text(c, locales.WfCanvasNodeGate()).FontSize(10).TextColor(tk.WarningText)
				case config.NodeInput:
					ui.Text(c, locales.WfCanvasNodeInput()).FontSize(10).TextColor(tk.InfoText)
				}
				ui.Spacer(c)
				if rt != nil && rt.status == wfNodeWaitingGate {
					if action.Button(c, locales.WfCanvasGateApprove(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
						m.approveWorkflowGate(n.ID)
					}
				}
			})
		})

		// Left Input Port (for non-Input nodes).
		if n.Kind != config.NodeInput {
			portBg := tk.BgContainer
			portBorder := tk.Border
			if canConnectTo {
				portBg = tk.Primary
				portBorder = tk.Primary
			}
			inPort := ui.ButtonBase(c.Key(wfCanvasKey("in:"+n.ID))).Label("in "+n.ID).
				Absolute().Left(-7).Top(wfPortY-7).Width(14).Height(14).
				Radius(7).Background(portBg).Border(2, portBorder).Cursor(ui.CursorPointer)
			if inPort.Hovered() {
				inPort.Background(tk.Primary).Border(2, tk.Primary)
			}
			if inPort.Clicked() {
				if m.wfCanvas.connectingFrom != "" && m.wfCanvas.connectingFrom != n.ID {
					if m.connectWorkflowNodes(m.wfCanvas.connectingFrom, n.ID) {
						m.wfCanvas.connectingFrom = ""
					}
				} else {
					m.wfCanvas.selectedNode = n.ID
				}
			}
		}

		// Right Output Port.
		outBg := tk.BgContainer
		outBorder := tk.Border
		if isConnSrc {
			outBg = tk.Primary
			outBorder = tk.Primary
		}
		outPort := ui.ButtonBase(c.Key(wfCanvasKey("out:"+n.ID))).Label("out "+n.ID).
			Absolute().Right(-7).Top(wfPortY-7).Width(14).Height(14).
			Radius(7).Background(outBg).Border(2, outBorder).Cursor(ui.CursorPointer)
		if outPort.Hovered() {
			outPort.Background(tk.Primary).Border(2, tk.Primary)
		}
		if outPort.Clicked() {
			if m.wfCanvas.connectingFrom == n.ID {
				m.wfCanvas.connectingFrom = ""
			} else {
				m.wfCanvas.connectingFrom = n.ID
				m.wfCanvas.selectedNode = n.ID
			}
		}
	})
	return deleteID, dragged
}

func wfNodeSnippet(n config.WorkflowNode, task string, rt *wfNodeRuntime) string {
	if rt != nil && strings.TrimSpace(rt.output) != "" {
		return strings.TrimSpace(rt.output)
	}
	switch n.Kind {
	case config.NodeInput:
		if strings.TrimSpace(task) != "" {
			return strings.TrimSpace(task)
		}
		return locales.WfCanvasTaskPlaceholder()
	case config.NodeShell:
		if n.Command != "" {
			return "$ " + n.Command
		}
		return "$ ..."
	case config.NodeGate:
		return locales.WfCanvasGatePending()
	default:
		return strings.TrimSpace(n.Prompt)
	}
}

func wfTagColor(kind string) display.TagColor {
	switch kind {
	case "processing":
		return display.TagProcessing
	case "warning":
		return display.TagWarning
	case "success":
		return display.TagSuccess
	case "error":
		return display.TagError
	default:
		var zero display.TagColor
		return zero
	}
}

func (m *Model) wfInspector(c *ui.Context, tk *theme.Tokens) {
	// Keyed by graph and node: each node's fields get their own edit
	// history, so undo in one node's field can never write another node's
	// old text, nor one of a graph loaded before.
	key := wfCanvasKey("insp:" + strconv.Itoa(m.wfCanvas.loads) + ":" + m.wfCanvas.selectedNode)
	ui.Scroll(c.Key(key)).Width(wfInspectorWidth).Shrink(0).Padding(12).Gap(12).Background(tk.BgContainer).Children(func() {
		m.wfRemovedGateCards(c, tk)
		m.wfEdgeInspectorCard(c, tk)
		n, _ := m.wfNodeByID(m.wfCanvas.selectedNode)
		if n == nil {
			ui.Text(c, locales.WfCanvasNoEdges()).FontSize(12).TextColor(tk.TextDescription)
			return
		}
		rt := m.wfRuntimeOf(n.ID)

		// Inspector header.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, n.Title).Grow(1).MinWidth(0).FontSize(14).FontWeight(600).TextColor(tk.Text).SingleLine()
			if n.Kind != config.NodeInput {
				if action.ActionIcon(c, lucide.Trash2(), small(locales.WfCanvasNodeDelete())).Label(locales.WfCanvasNodeDelete()).Clicked() {
					m.deleteWorkflowNode(n.ID)
					return
				}
			}
		})

		// Node title editor.
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.WfCanvasNodeTitle())
			field.Input(c, &n.Title, field.InputProps{Size: theme.Small}).Label(locales.WfCanvasNodeTitle())
		})

		switch n.Kind {
		case config.NodeInput:
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.NewSessionFolder())
				field.Input(c, &m.wfCanvas.cwd, field.InputProps{Size: theme.Small, Placeholder: "/path/to/project"}).Label(locales.NewSessionFolder())
			})
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.WfCanvasNodeInput())
				field.TextArea(c, &m.wfCanvas.task, field.TextAreaProps{
					Placeholder: locales.WfCanvasTaskPlaceholder(),
					MinRows:     4,
					MaxRows:     10,
				}).Label(locales.WfCanvasNodeInput())
			})
			if !m.wfCanvas.running {
				if action.Button(c, locales.WfCanvasRun(), action.ButtonProps{Variant: action.Primary}).Clicked() {
					m.startWorkflowCanvas()
				}
			}

		case config.NodeAgent:
			// Engine selector with live quota badge.
			providers := m.core.Providers()
			best, hasBest := m.bestQuotaProvider(providers)
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.WfCanvasNodeEngine())
				ui.Column(c).Gap(4).Children(func() {
					for _, p := range providers {
						selected := n.Provider == string(p)
						btn := ui.ButtonBase(c.Key(wfCanvasKey("eng:"+n.ID+":"+string(p)))).Label(providerName(p)).
							Row().Gap(8).Padding(6, 8).Radius(tk.BorderRadius).AlignItems(ui.Center).Cursor(ui.CursorPointer).
							Border(1, tk.BorderSecondary).Background(tk.FillQuaternary)
						if selected {
							btn.Border(1, tk.Primary).Background(tk.FillSecondary)
						}
						btn.Children(func() {
							providerAvatar(c, tk, p, agent.StatusIdle, 18)
							ui.Text(c, providerName(p)).Grow(1).FontSize(12).FontWeight(500).TextColor(tk.Text)
							m.quotaHintTag(c, p, best, hasBest)
						})
						if btn.Clicked() {
							n.Provider = string(p)
							n.Model = ""
							n.Effort = ""
						}
					}
				})
			})

			// Optional Agent Profile selector (binds persona instructions + default model/permission).
			if profiles := m.profiles().Profiles(); len(profiles) > 0 {
				ui.Column(c).Gap(4).Children(func() {
					formLabel(c, tk, locales.WfCanvasNodeProfile())
					profOpts := make([]pickOption, 0, len(profiles)+1)
					profOpts = append(profOpts, pickOption{Value: "", Label: locales.WfCanvasNodeProfileNone()})
					for _, pr := range profiles {
						lbl := pr.Name
						if pr.Provider != "" {
							lbl += " · " + providerName(pr.Provider)
						}
						profOpts = append(profOpts, pickOption{Value: pr.ID, Label: lbl})
					}
					prevProf := n.Profile
					picker(c.Key(wfCanvasKey("prof:"+n.ID)), &n.Profile, profOpts, pickerProps{Small: true}).Label(locales.WfCanvasNodeProfile())
					if n.Profile != prevProf && n.Profile != "" {
						for _, pr := range profiles {
							if pr.ID == n.Profile {
								if pr.Provider.Valid() {
									n.Provider = string(pr.Provider)
								}
								if pr.Model != "" {
									n.Model = pr.Model
								}
								if pr.Permission != "" {
									n.Permission = string(pr.Permission)
								}
								break
							}
						}
					}
				})
			}

			// Optional per-node Model & Reasoning Effort selectors.
			nodeProv := agent.Provider(n.Provider)
			if !nodeProv.Valid() {
				nodeProv = agent.Claude
			}
			models := m.core.Models(nodeProv)
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.WfCanvasNodeModel())
				modelOpts := make([]pickOption, 0, len(models)+2)
				modelOpts = append(modelOpts, pickOption{Value: "", Label: locales.ModelDefault()})
				seenModel := n.Model == ""
				for _, md := range models {
					lbl := md.Name
					if lbl == "" {
						lbl = md.ID
					}
					modelOpts = append(modelOpts, pickOption{Value: md.ID, Label: lbl})
					if md.ID == n.Model {
						seenModel = true
					}
				}
				if !seenModel && n.Model != "" {
					modelOpts = append(modelOpts, pickOption{Value: n.Model, Label: n.Model})
				}
				picker(c.Key(wfCanvasKey("mdl:"+n.ID)), &n.Model, modelOpts, pickerProps{Small: true}).Label(locales.WfCanvasNodeModel())
			})
			efforts := []string{"low", "medium", "high", "max"}
			for _, md := range models {
				if md.ID == n.Model && len(md.Efforts) > 0 {
					efforts = md.Efforts
					break
				}
			}
			if len(efforts) > 0 {
				ui.Column(c).Gap(4).Children(func() {
					formLabel(c, tk, locales.WfCanvasNodeEffort())
					effOpts := make([]pickOption, 0, len(efforts)+1)
					effOpts = append(effOpts, pickOption{Value: "", Label: locales.ModelDefault()})
					for _, ef := range efforts {
						effOpts = append(effOpts, pickOption{Value: ef, Label: ef})
					}
					picker(c.Key(wfCanvasKey("eff:"+n.ID)), &n.Effort, effOpts, pickerProps{Small: true}).Label(locales.WfCanvasNodeEffort())
				})
			}

			// Permission selector.
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.WfCanvasNodePermission())
				ui.Row(c).Gap(6).Wrap().Children(func() {
					for _, perm := range agent.Permissions(agent.Provider(n.Provider)) {
						variant := action.ButtonVariant(0)
						if n.Permission == string(perm) {
							variant = action.Primary
						}
						if action.Button(c.Key(wfCanvasKey("perm:"+n.ID+":"+string(perm))), permissionName(perm), action.ButtonProps{
							Size:    theme.Small,
							Variant: variant,
						}).Clicked() {
							n.Permission = string(perm)
						}
					}
				})
			})

			// Per-node Worktree isolation toggle.
			choice.Checkbox(c.Key(wfCanvasKey("wt:"+n.ID)), &n.Worktree, locales.WfCanvasNodeWorktree(), choice.CheckboxProps{})

			// Prompt template editor.
			ui.Column(c).Gap(4).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					formLabel(c, tk, locales.WfCanvasNodePrompt())
					ui.Spacer(c)
					if action.Button(c, "+task", action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
						n.Prompt += "{{task}}"
					}
					if action.Button(c, "+upstream", action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
						n.Prompt += "{{upstream}}"
					}
				})
				field.TextArea(c, &n.Prompt, field.TextAreaProps{
					MinRows: 4,
					MaxRows: 10,
				}).Label(locales.WfCanvasNodePrompt())
				ui.Text(c, locales.WfCanvasNodePromptHint()).FontSize(11).TextColor(tk.TextDescription)
			})

		case config.NodeShell:
			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.WfCanvasNodeCommand())
				field.Input(c, &n.Command, field.InputProps{
					Size:        theme.Small,
					Placeholder: "go test ./...",
				}).Label(locales.WfCanvasNodeCommand())
			})

		case config.NodeGate:
			ui.Text(c, locales.WfCanvasGatePending()).FontSize(12).TextColor(tk.WarningText)
			if rt != nil && rt.status == wfNodeWaitingGate {
				ui.Column(c).Gap(4).Children(func() {
					formLabel(c, tk, locales.WfCanvasGateNote())
					field.TextArea(c, &rt.gateNote, field.TextAreaProps{
						MinRows: 3,
						MaxRows: 6,
					}).Label(locales.WfCanvasGateNote())
				})
				if action.Button(c, locales.WfCanvasGateApprove(), action.ButtonProps{Variant: action.Primary}).Clicked() {
					m.approveWorkflowGate(n.ID)
				}
			}
		}

		// Connections inspector (incoming + outgoing edges with 1-click disconnect).
		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
		ui.Column(c).Gap(6).Children(func() {
			formLabel(c, tk, locales.WfCanvasEdgesHeader())
			foundEdge := false
			for _, e := range m.wfCanvas.graph.Edges {
				if e.From != n.ID && e.To != n.ID {
					continue
				}
				foundEdge = true
				fromN, _ := m.wfNodeByID(e.From)
				toN, _ := m.wfNodeByID(e.To)
				fromName, toName := e.From, e.To
				if fromN != nil {
					fromName = fromN.Title
				}
				if toN != nil {
					toName = toN.Title
				}
				ui.Row(c.Key(wfCanvasKey("edge:"+e.From+":"+e.To))).Gap(6).Padding(4, 8).Radius(tk.BorderRadiusSM).
					Background(tk.FillQuaternary).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf("%s → %s", fromName, toName)).Grow(1).MinWidth(0).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
					if action.ActionIcon(c, lucide.Unlink(), small(locales.WfCanvasEdgeRemove())).Label(locales.WfCanvasEdgeRemove() + " " + e.From + " " + e.To).Clicked() {
						m.disconnectWorkflowEdge(e.From, e.To)
					}
				})
			}
			if !foundEdge {
				ui.Text(c, locales.WfCanvasNoEdges()).FontSize(11).TextColor(tk.TextDescription)
			}
		})

		// Live output & Jump to underlying session.
		if rt != nil && (strings.TrimSpace(rt.output) != "" || rt.sessionID != "") {
			ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
			ui.Column(c).Gap(6).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					formLabel(c, tk, locales.WfCanvasOutputHeader())
					ui.Spacer(c)
					if rt.sessionID != "" {
						if action.Button(c, locales.WfCanvasOpenSession(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
							m.wfCanvas.open = false
							m.Select(rt.sessionID)
							m.showSession()
						}
					}
				})
				if strings.TrimSpace(rt.output) != "" {
					ui.Scroll(c).MaxHeight(260).Padding(8).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).
						Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, rt.output).FontSize(12).TextColor(tk.Text).Selectable()
					})
				}
			})
		}
	})
}

func (m *Model) wfEdgeInspectorCard(c *ui.Context, tk *theme.Tokens) {
	from, to, ok := splitWfEdgeKey(m.wfCanvas.selectedEdge)
	if !ok {
		return
	}
	edgeIdx := -1
	for i := range m.wfCanvas.graph.Edges {
		if m.wfCanvas.graph.Edges[i].From == from && m.wfCanvas.graph.Edges[i].To == to {
			edgeIdx = i
			break
		}
	}
	if edgeIdx < 0 {
		return
	}
	e := &m.wfCanvas.graph.Edges[edgeIdx]
	fromTitle, toTitle := from, to
	if fn, _ := m.wfNodeByID(from); fn != nil {
		fromTitle = fn.Title
	}
	if tn, _ := m.wfNodeByID(to); tn != nil {
		toTitle = tn.Title
	}

	ui.Column(c.Key(wfCanvasKey("edge-insp:"+from+":"+to))).Padding(10).Gap(8).
		Radius(tk.BorderRadius).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.WfCanvasEdgeTitle()).FontSize(12).FontWeight(600).TextColor(tk.Text).Grow(1)
			if action.ActionIcon(c, lucide.Trash2(), small(locales.WfCanvasDeleteSelected())).Clicked() {
				m.disconnectWorkflowEdge(from, to)
				m.wfCanvas.selectedEdge = ""
				return
			}
		})
		ui.Text(c, fromTitle+" → "+toTitle).FontSize(11.5).TextColor(tk.TextSecondary).SingleLine()

		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.WfCanvasEdgeCondition())
			field.Select(c, &e.Condition, field.SelectProps{
				Size: theme.Small,
				Options: []field.SelectOption{
					{Value: config.EdgeAlways, Label: locales.WfCanvasEdgeAlways()},
					{Value: config.EdgeOnSuccess, Label: locales.WfCanvasEdgeOnSuccess()},
					{Value: config.EdgeOnFailure, Label: locales.WfCanvasEdgeOnFailure()},
				},
			}).Label(locales.WfCanvasEdgeCondition())
		})

		choice.Checkbox(c, &e.Loop, locales.WfCanvasEdgeLoop(), choice.CheckboxProps{})
		if e.Loop {
			if e.MaxIterations <= 0 {
				e.MaxIterations = config.DefaultLoopMaxIterations
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, locales.WfCanvasEdgeMaxLoops()).FontSize(12).TextColor(tk.TextSecondary).Grow(1)
				if action.Button(c.Key(wfCanvasKey("loop-dec")), "-", action.ButtonProps{Size: theme.Small}).
					Disabled(e.MaxIterations <= 1).Clicked() {
					e.MaxIterations--
				}
				ui.Text(c, strconv.Itoa(e.MaxIterations)).Font("monospace").FontWeight(600).TextColor(tk.Text)
				if action.Button(c.Key(wfCanvasKey("loop-inc")), "+", action.ButtonProps{Size: theme.Small}).
					Disabled(e.MaxIterations >= config.MaxLoopIterations).Clicked() {
					e.MaxIterations++
				}
			})
		}
	})
}
