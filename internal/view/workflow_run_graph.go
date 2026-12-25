package view

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

const (
	wfRunNodeW = float32(196)
	wfRunNodeH = float32(68)
	wfRunPortY = float32(34)
)

// wfRunFlowCanvas renders an interactive, live animated 2D DAG flow viewport
// inside the Run detail page: active edges stream animated dashes + traveling
// Bezier pulse packets, running/waiting nodes emit a soft pulsing aura, and
// clicking any node immediately opens its live execution log drawer below.
func (m *Model) wfRunFlowCanvas(c *ui.Context, tk *theme.Tokens, r wfengine.RunRecord, ordered []config.WorkflowNode, inspectedID string, tplUpdated bool) {
	if len(ordered) == 0 {
		return
	}
	nodes := wfRunGraphNodes(r.Graph)
	if len(nodes) == 0 {
		return
	}
	edges := r.Graph.Edges
	orderIdx := make(map[string]int, len(ordered))
	for i, n := range ordered {
		orderIdx[n.ID] = i + 1
	}

	statuses := make(map[string]wfengine.NodeStatus, len(nodes))
	var activeNode *config.WorkflowNode
	var activeTitle string
	for i := range nodes {
		n := &nodes[i]
		st := wfengine.NodeIdle
		if ns := r.Nodes[n.ID]; ns != nil {
			st = ns.Status
		}
		statuses[n.ID] = st
		if st == wfengine.NodeWaitingGate {
			activeNode = n
			activeTitle = n.Title
		} else if st == wfengine.NodeRunning && activeNode == nil {
			activeNode = n
			activeTitle = n.Title
		} else if st == wfengine.NodeFailed && activeNode == nil {
			activeNode = n
		}
	}

	if m.wfCanvas.runPanX == nil {
		m.wfCanvas.runPanX = map[string]float32{}
		m.wfCanvas.runPanY = map[string]float32{}
		m.wfCanvas.runPanManual = map[string]bool{}
	}
	if !m.wfCanvas.runPanManual[r.ID] {
		if activeNode != nil && (activeNode.X > 260 || activeNode.Y > 150) {
			px := float32(180) - activeNode.X
			py := float32(84) - activeNode.Y
			if px > 0 {
				px = 0
			}
			if py > 0 {
				py = 0
			}
			m.wfCanvas.runPanX[r.ID] = px
			m.wfCanvas.runPanY[r.ID] = py
		} else {
			m.wfCanvas.runPanX[r.ID] = 0
			m.wfCanvas.runPanY[r.ID] = 0
		}
	}
	panX := m.wfCanvas.runPanX[r.ID]
	panY := m.wfCanvas.runPanY[r.ID]

	vpHeight := float32(236)
	if m.wfCanvas.runGraphTall {
		vpHeight = 460
	}

	ui.Column(c.Key(wfStepKey("flow-wrap:"+r.ID))).Radius(tk.BorderRadiusLG).
		Border(1, tk.BorderSecondary).Background(tk.BgContainer).Clip().Children(func() {
		// Compact live flow header bar.
		ui.Row(c).MinHeight(36).Shrink(0).Padding(6, 10).Gap(8).AlignItems(ui.Center).
			Background(tk.BgContainerSecondary).Children(func() {
			ui.Icon(c, lucide.Workflow()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.WfRunsFlowTitle()).FontSize(12).FontWeight(600).TextColor(tk.Text).Shrink(0)
			if activeTitle != "" && !r.Status.Terminal() {
				ui.Text(c, "·").FontSize(12).TextColor(tk.TextTertiary).Shrink(0)
				ui.Text(c, activeTitle).FontSize(11.5).FontWeight(500).TextColor(tk.Primary).SingleLine().Grow(1).MinWidth(0)
			} else {
				ui.Spacer(c)
			}
			if activeNode != nil {
				if action.Button(c.Key(wfStepKey("flow-focus:"+r.ID)), locales.WfRunsFlowFocusActive(), action.ButtonProps{
					Size: theme.Small,
				}).Shrink(0).Clicked() {
					m.wfCanvas.runPanManual[r.ID] = false
					px := float32(180) - activeNode.X
					py := float32(84) - activeNode.Y
					if px > 0 {
						px = 0
					}
					if py > 0 {
						py = 0
					}
					m.wfCanvas.runPanX[r.ID] = px
					m.wfCanvas.runPanY[r.ID] = py
				}
			}
			if action.Button(c.Key(wfStepKey("flow-reset:"+r.ID)), locales.WfRunsFlowResetView(), action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				m.wfCanvas.runPanX[r.ID] = 0
				m.wfCanvas.runPanY[r.ID] = 0
				m.wfCanvas.runPanManual[r.ID] = true
			}
			expandLbl := locales.WfRunsFlowExpand()
			if m.wfCanvas.runGraphTall {
				expandLbl = locales.WfRunsFlowCollapse()
			}
			if action.Button(c.Key(wfStepKey("flow-size:"+r.ID)), expandLbl, action.ButtonProps{
				Size: theme.Small,
			}).Shrink(0).Clicked() {
				m.wfCanvas.runGraphTall = !m.wfCanvas.runGraphTall
			}
		})

		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

		if tplUpdated {
			ui.Row(c.Key(wfStepKey("flow-stale:"+r.ID))).Shrink(0).Padding(6, 10).Gap(8).AlignItems(ui.Center).
				Background(tk.WarningBg).Children(func() {
				ui.Icon(c, lucide.TriangleAlert()).FontSize(13).TextColor(tk.WarningText).Shrink(0)
				ui.Text(c, locales.WfRunsFlowSnapshotNotice()).FontSize(11.5).TextColor(tk.WarningText).Grow(1).MinWidth(0)
				if m.canSyncTemplateOnRerun() {
					if action.Button(c.Key(wfStepKey("flow-sync-rerun:"+r.ID)), locales.WfRunsSyncTemplateRerun(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Shrink(0).Clicked() {
						m.openWorkflowRerunModalWithSync(r, "", true)
					}
				}
				if m.hasHeadlessWorkflowEngine() {
					if action.Button(c.Key(wfStepKey("flow-run-latest:"+r.ID)), locales.WfRunsRunLatestNew(), action.ButtonProps{
						Size: theme.Small,
					}).Shrink(0).Clicked() {
						m.rerunWorkflowRun(r)
					}
				}
			})
			ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
		}

		// GPU-painted live flow viewport.
		nodesSnap := make([]config.WorkflowNode, len(nodes))
		copy(nodesSnap, nodes)
		edgesSnap := make([]config.WorkflowEdge, len(edges))
		copy(edgesSnap, edges)

		viewport := ui.Box(c.Key(wfStepKey("flow-vp:" + r.ID))).Height(vpHeight).Shrink(0).Clip().Background(tk.BgLayout).
			Draw(func(p *ui.Painter, rect ui.Rect) {
				drawWorkflowGrid(p, rect, panX, panY, tk.BorderSecondary)
				drawWorkflowRunFlow(p, rect, nodesSnap, edgesSnap, statuses, panX, panY, inspectedID, tk)
			})

		viewport.Children(func() {
			// Background drag-to-pan layer behind node cards.
			bg := ui.Box(c.Key(wfStepKey("flow-bg:" + r.ID))).Absolute().Top(0).Left(0).Right(0).Bottom(0).Cursor(ui.CursorGrab)
			if dx, dy, ok := bg.Dragged(); ok {
				m.wfCanvas.runPanX[r.ID] += dx
				m.wfCanvas.runPanY[r.ID] += dy
				m.wfCanvas.runPanManual[r.ID] = true
			}

			// Interactive live node cards.
			for _, n := range nodes {
				st := r.Nodes[n.ID]
				status := wfengine.NodeIdle
				if st != nil {
					status = st.Status
				}
				idx := orderIdx[n.ID]
				if idx == 0 {
					idx = 1
				}
				m.wfRunFlowNodeCard(c, tk, r.ID, idx, n, st, status, panX, panY, inspectedID == n.ID)
			}
		})

		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
		ui.Row(c).Padding(5, 10).Gap(8).AlignItems(ui.Center).Background(tk.BgContainerSecondary).Children(func() {
			ui.Text(c, locales.WfRunsClickNodeLogHint()).FontSize(11).TextColor(tk.TextTertiary).SingleLine().Grow(1).MinWidth(0)
			ui.Text(c, locales.WfRunsFlowDragHint()).FontSize(11).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
		})
	})
}

func (m *Model) wfRunFlowNodeCard(
	c *ui.Context,
	tk *theme.Tokens,
	runID string,
	idx int,
	n config.WorkflowNode,
	st *wfengine.NodeState,
	status wfengine.NodeStatus,
	panX, panY float32,
	selected bool,
) {
	accent := tk.Border
	border := tk.BorderSecondary
	bg := tk.BgElevated
	switch n.Kind {
	case config.NodeInput:
		accent = tk.InfoText
	case config.NodeShell:
		accent = tk.TextSecondary
	case config.NodeGate:
		accent = tk.WarningText
	default:
		accent = tk.Primary
	}
	switch status {
	case wfengine.NodeRunning:
		accent = tk.Primary
		border = tk.Primary
		bg = tk.PrimaryBg.Mix(tk.BgElevated, 0.72)
	case wfengine.NodeWaitingGate:
		accent = tk.WarningText
		border = tk.WarningText
		bg = tk.WarningBg.Mix(tk.BgElevated, 0.72)
	case wfengine.NodeDone:
		accent = tk.SuccessText
		border = tk.SuccessBorder
	case wfengine.NodeFailed:
		accent = tk.ErrorText
		border = tk.ErrorBorder
		bg = tk.ErrorBg.Mix(tk.BgElevated, 0.78)
	case wfengine.NodeSkipped:
		accent = tk.TextTertiary
		border = tk.BorderSecondary
	}
	if selected {
		border = tk.Primary
	}

	left := n.X + panX
	top := n.Y + panY
	label := fmt.Sprintf("%d. %s", idx, n.Title)

	card := ui.ButtonBase(c.Key(wfStepKey("flownode:"+runID+":"+n.ID))).Label(label).
		Absolute().Left(left).Top(top).Width(wfRunNodeW).Height(wfRunNodeH).
		Column().Radius(10).Background(bg).Border(1.5, border).Clip().Cursor(ui.CursorPointer).
		Shadow(0, 2, 8, 0, ui.RGBA(15, 23, 42, 0.08))
	if selected {
		card.Border(2, tk.Primary)
	} else if card.Hovered() {
		card.Border(1.5, tk.Primary)
	}
	if status == wfengine.NodeSkipped {
		card.Opacity(0.65)
	}

	card.Children(func() {
		// Top colored status accent bar.
		ui.Box(c).Height(3).Shrink(0).Background(accent)

		ui.Column(c).Grow(1).Padding(7, 10).Gap(5).Justify(ui.Center).Children(func() {
			// Title row with live status icon.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				m.wfNodeStateIcon(c, tk, status, 13)
				ui.Text(c, label).Grow(1).MinWidth(0).FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
			})
			// Metadata row: kind/provider + attempts + elapsed duration.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				sub := wfRunFlowNodeSubtitle(n)
				ui.Text(c, sub).FontSize(10.5).TextColor(tk.TextDescription).SingleLine().Grow(1).MinWidth(0)
				if n.Worktree {
					ui.Icon(c, lucide.GitBranch()).FontSize(10.5).TextColor(tk.Primary).Shrink(0)
				}
				if st != nil && st.Attempts > 1 {
					ui.Text(c, fmt.Sprintf("#%d", st.Attempts)).Font("monospace").FontSize(10).FontWeight(600).TextColor(tk.Primary).Shrink(0)
				}
				if dur := formatWfNodeDuration(st); dur != "" {
					ui.Text(c, dur).Font("monospace").FontSize(10).TextColor(tk.TextTertiary).Shrink(0)
				}
			})
		})
	})

	if card.Clicked() {
		m.toggleWorkflowInspectedNode(runID, n.ID)
	}
}

func wfRunFlowNodeSubtitle(n config.WorkflowNode) string {
	switch n.Kind {
	case config.NodeInput:
		return locales.WfCanvasNodeInput()
	case config.NodeShell:
		if cmd := strings.TrimSpace(n.Command); cmd != "" {
			return cmd
		}
		return "Shell"
	case config.NodeGate:
		return locales.WfCanvasNodeGate()
	default:
		if p := strings.TrimSpace(n.Provider); p != "" {
			return p
		}
		return "Agent"
	}
}

// wfRunGraphNodes normalizes and gently compacts a workflow graph's coordinates
// for the Run detail viewport while preserving relative topology and preventing
// node overlap.
func wfRunGraphNodes(g config.WorkflowGraph) []config.WorkflowNode {
	if len(g.Nodes) == 0 {
		return nil
	}
	cl := g.Clone()
	allZero := true
	for _, n := range cl.Nodes {
		if n.X != 0 || n.Y != 0 {
			allZero = false
			break
		}
	}
	if allZero && len(cl.Nodes) > 1 {
		config.AutoLayoutWorkflow(&cl)
	}
	minX, minY := cl.Nodes[0].X, cl.Nodes[0].Y
	for _, n := range cl.Nodes[1:] {
		if n.X < minX {
			minX = n.X
		}
		if n.Y < minY {
			minY = n.Y
		}
	}
	const (
		padX   = float32(28)
		padY   = float32(26)
		scaleX = float32(0.88)
		scaleY = float32(0.78)
	)
	for i := range cl.Nodes {
		cl.Nodes[i].X = padX + (cl.Nodes[i].X-minX)*scaleX
		cl.Nodes[i].Y = padY + (cl.Nodes[i].Y-minY)*scaleY
	}
	return cl.Nodes
}

func drawWorkflowRunFlow(
	p *ui.Painter,
	r ui.Rect,
	nodes []config.WorkflowNode,
	edges []config.WorkflowEdge,
	statuses map[string]wfengine.NodeStatus,
	panX, panY float32,
	inspectedID string,
	tk *theme.Tokens,
) {
	byID := make(map[string]config.WorkflowNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	nowSec := float32(p.Now().UnixMilli()%60000) / 1000.0
	pulse := float32(0.5 + 0.5*math.Sin(float64(nowSec)*4.2))
	anyAnimated := false

	// 1. Pulsing aura behind running / waiting-gate nodes.
	for _, n := range nodes {
		st := statuses[n.ID]
		if st != wfengine.NodeRunning && st != wfengine.NodeWaitingGate {
			continue
		}
		anyAnimated = true
		col := tk.Primary
		if st == wfengine.NodeWaitingGate {
			col = tk.WarningText
		}
		spread := float32(4 + 5*pulse)
		glow := ui.Rect{
			X: r.X + n.X + panX - spread,
			Y: r.Y + n.Y + panY - spread,
			W: wfRunNodeW + spread*2,
			H: wfRunNodeH + spread*2,
		}
		p.Fill(glow, col.Alpha(0.08+0.12*pulse), 14)
	}

	// 2. Curved Bezier edges with flowing dashes and traveling energy packets.
	for _, e := range edges {
		from, ok1 := byID[e.From]
		to, ok2 := byID[e.To]
		if !ok1 || !ok2 {
			continue
		}
		x1 := r.X + from.X + panX + wfRunNodeW
		y1 := r.Y + from.Y + panY + wfRunPortY
		x2 := r.X + to.X + panX
		y2 := r.Y + to.Y + panY + wfRunPortY

		var cx1, cy1, cx2, cy2 float32
		if e.Loop {
			arcY := max(y1, y2) + 74
			cx1, cy1 = x1+42, arcY
			cx2, cy2 = x2-42, arcY
		} else {
			dx := float32(math.Abs(float64(x2-x1))) * 0.45
			if dx < 40 {
				dx = 40
			}
			if dx > 140 {
				dx = 140
			}
			cx1, cy1 = x1+dx, y1
			cx2, cy2 = x2-dx, y2
		}

		var path ui.Path
		path.MoveTo(x1, y1).CubeTo(cx1, cy1, cx2, cy2, x2, y2)

		fromSt, toSt := statuses[e.From], statuses[e.To]
		color := tk.Border
		width := float32(1.7)
		animated := false
		glowTrack := false

		switch {
		case toSt == wfengine.NodeRunning || (fromSt == wfengine.NodeRunning && toSt == wfengine.NodeIdle):
			color = tk.Primary
			width = 2.3
			animated = true
			glowTrack = true
		case toSt == wfengine.NodeWaitingGate:
			color = tk.WarningText
			width = 2.3
			animated = true
			glowTrack = true
		case toSt == wfengine.NodeFailed || (e.Condition == config.EdgeOnFailure && fromSt == wfengine.NodeFailed):
			color = tk.ErrorText
			width = 2.1
		case fromSt == wfengine.NodeDone && toSt == wfengine.NodeDone:
			color = tk.SuccessText
			width = 2.1
			glowTrack = true
		case e.From == inspectedID || e.To == inspectedID:
			color = tk.Primary
			width = 2.1
		case e.Loop:
			color = tk.Primary.Alpha(0.55)
			width = 1.8
		case e.Condition == config.EdgeOnFailure:
			color = tk.ErrorText.Alpha(0.45)
		case e.Condition == config.EdgeOnSuccess:
			color = tk.SuccessText.Alpha(0.45)
		}

		if glowTrack {
			var halo ui.Path
			halo.MoveTo(x1, y1).CubeTo(cx1, cy1, cx2, cy2, x2, y2)
			p.StrokePath(halo.Cap(ui.RoundCap), width+3.2, color.Alpha(0.16))
		}

		if animated {
			anyAnimated = true
			p.StrokePath(&path, width, color.Alpha(0.28))
			var dashPath ui.Path
			dashPath.MoveTo(x1, y1).CubeTo(cx1, cy1, cx2, cy2, x2, y2)
			dashPath.Dash(-nowSec*52, 10, 6)
			p.StrokePath(dashPath.Cap(ui.RoundCap), width, color)

			// Two glowing traveling energy packets streaming along the Bezier curve.
			for k := range 2 {
				t := float32(math.Mod(float64(nowSec)*0.65+float64(k)*0.5, 1.0))
				px, py := evalCubicBezier(x1, y1, cx1, cy1, cx2, cy2, x2, y2, t)
				var outer, inner ui.Path
				p.FillPath(outer.Circle(px, py, 5.2), color.Alpha(0.28))
				p.FillPath(inner.Circle(px, py, 2.5), color)
			}
		} else if e.Loop {
			var dashPath ui.Path
			dashPath.MoveTo(x1, y1).CubeTo(cx1, cy1, cx2, cy2, x2, y2)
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

	// 3. Connection port dots on the left & right edges of each node.
	for _, n := range nodes {
		col := tk.Border
		switch statuses[n.ID] {
		case wfengine.NodeRunning:
			col = tk.Primary
		case wfengine.NodeWaitingGate:
			col = tk.WarningText
		case wfengine.NodeDone:
			col = tk.SuccessText
		case wfengine.NodeFailed:
			col = tk.ErrorText
		}
		ly := r.Y + n.Y + panY + wfRunPortY
		if n.Kind != config.NodeInput {
			var lp ui.Path
			p.FillPath(lp.Circle(r.X+n.X+panX, ly, 3.2), col)
		}
		var rp ui.Path
		p.FillPath(rp.Circle(r.X+n.X+panX+wfRunNodeW, ly, 3.2), col)
	}

	if anyAnimated {
		p.AnimationFrame()
	}
}

func evalCubicBezier(x0, y0, cx1, cy1, cx2, cy2, x1, y1, t float32) (float32, float32) {
	u := 1 - t
	tt := t * t
	uu := u * u
	uuu := uu * u
	ttt := tt * t
	x := uuu*x0 + 3*uu*t*cx1 + 3*u*tt*cx2 + ttt*x1
	y := uuu*y0 + 3*uu*t*cy1 + 3*u*tt*cy2 + ttt*y1
	return x, y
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
