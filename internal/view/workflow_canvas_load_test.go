package view

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestWorkflowCanvasUndoNeverReachesAnotherGraph keeps a node's edit
// history to the graph it was made in: templates share node IDs, and an
// undo after loading another one must not write the old graph's text into
// the new graph's node.
func TestWorkflowCanvasUndoNeverReachesAnotherGraph(t *testing.T) {
	m := NewModel(newFakeCore())
	m.OpenWorkflowCanvas()
	m.loadWorkflowGraph(twoShellGraph())
	tt := newTester(t, m)
	m.wfCanvas.selectedNode = "a"
	tt.Frame()
	clickCommandField(t, tt)
	tt.Type(" lint")
	tt.Frame()

	other := twoShellGraph()
	other.ID = "test:other"
	other.Nodes[1].Command = "make other"
	m.loadWorkflowGraph(other)
	m.wfCanvas.selectedNode = "a"
	tt.Frame()
	clickCommandField(t, tt)
	tt.Key(ui.Super, ui.KeyZ)
	tt.Frame()

	if a, _ := m.wfNodeByID("a"); a.Command != "make other" {
		t.Fatalf("undo wrote %q into the new graph's node", a.Command)
	}
}
