package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

// wfRemovedGates are the gates the run waits at whose nodes are no longer
// on the canvas. A run follows the graph it started with, so a gate deleted
// while it ran still holds it, and only these cards let the user approve it.
func (m *Model) wfRemovedGates() []config.WorkflowNode {
	if !m.wfCanvas.running {
		return nil
	}
	var out []config.WorkflowNode
	for _, n := range m.wfCanvas.run.graph.Nodes {
		rt := m.wfRuntimeOf(n.ID)
		if rt == nil || rt.status != wfNodeWaitingGate {
			continue
		}
		if live, _ := m.wfNodeByID(n.ID); live == nil {
			out = append(out, n)
		}
	}
	return out
}

// wfRemovedGateCards draws an approval card for each removed gate the run
// waits at, above the inspector's own content.
func (m *Model) wfRemovedGateCards(c *ui.Context, tk *theme.Tokens) {
	for _, n := range m.wfRemovedGates() {
		rt := m.wfRuntimeOf(n.ID)
		id := n.ID
		ui.Column(c.Key(wfCanvasKey("gone-gate:"+id))).Gap(6).Padding(10).Radius(tk.BorderRadius).
			Border(1, tk.WarningBorder).Background(tk.WarningBg).Children(func() {
			ui.Text(c, n.Title).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
			ui.Text(c, locales.WfCanvasGateRemoved()).FontSize(12).TextColor(tk.WarningText)
			field.TextArea(c, &rt.gateNote, field.TextAreaProps{MinRows: 2, MaxRows: 5}).Label(locales.WfCanvasGateNote())
			if action.Button(c, locales.WfCanvasGateApprove(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				m.approveWorkflowGate(id)
			}
		})
	}
}
