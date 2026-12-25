package blocks

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/dossier"
)

func TestApplyReplanPivotToOpsReplyAndPolicyGateOnExternalWrite(t *testing.T) {
	reg := NewRegistry()
	goDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module demo\n"), 0o600)

	initial := dossier.ExecutionPlan{
		ID:        "plan-pivot",
		DossierID: "dos-pivot",
		Revision:  1,
		Status:    dossier.PlanRunning,
		Worktree:  true,
		Steps: []dossier.PlanStep{
			{ID: "s1", BlockID: BlockAnalyzeRoot, Title: "Root Cause", Goal: "Trace 504", Enabled: true, Status: dossier.StepDone},
			{ID: "s2", BlockID: BlockImplCode, Title: "Fix Code", Goal: "Patch query", DependsOn: []string{"s1"}, Enabled: true, Status: dossier.StepPending},
			{ID: "s3", BlockID: BlockVerifyShell, Title: "Tests", Goal: "go test", DependsOn: []string{"s2"}, Enabled: true, Status: dossier.StepPending},
		},
	}

	// Scenario: s1 discovered missing prod DB index (not a code bug!) -> replace remaining
	// with reply draft + external Jira sync. Policy MUST inject a human gate before external_write!
	pivoted, err := ApplyReplan(initial, dossier.ReplanDecision{
		Action:      "replace_remaining",
		Reason:      "Not a code bug: missing prod DB index idx_orders_exported_at",
		InsertAfter: "s1",
		NewSteps: []dossier.PlanStep{
			{BlockID: BlockDeliverReply, Title: "Draft Ops Reply", Goal: "Summarize DBA index SQL for WeCom"},
			{BlockID: BlockDeliverSyncExt, Title: "Comment on Jira", Goal: "Post root cause on PROJ-1428"},
		},
	}, reg, PolicyContext{ProjectDir: goDir, IsGitRepo: true}, time.Now())
	if err != nil {
		t.Fatalf("ApplyReplan: %v", err)
	}
	if pivoted.Revision != 2 || pivoted.ReplanCount != 1 {
		t.Fatalf("expected revision=2 replanCount=1, got rev=%d count=%d", pivoted.Revision, pivoted.ReplanCount)
	}
	// s2 and s3 must be skipped; s1 stays done.
	if pivoted.Steps[0].Status != dossier.StepDone {
		t.Fatalf("s1 should remain done, got %s", pivoted.Steps[0].Status)
	}
	if pivoted.Steps[1].Status != dossier.StepSkipped || pivoted.Steps[1].Enabled {
		t.Fatalf("s2 should be skipped, got %+v", pivoted.Steps[1])
	}
	if pivoted.Steps[2].Status != dossier.StepSkipped || pivoted.Steps[2].Enabled {
		t.Fatalf("s3 should be skipped, got %+v", pivoted.Steps[2])
	}

	// Verify Policy auto-injected a human approval gate before deliver.sync-external!
	foundGate := false
	foundSync := false
	for _, st := range pivoted.Steps {
		if st.Enabled && st.BlockID == BlockGateConfirm && st.AddedByPolicy == PolicyGateExternalWrite {
			foundGate = true
		}
		if st.Enabled && st.BlockID == BlockDeliverSyncExt {
			foundSync = true
			if !foundGate {
				t.Fatalf("deliver.sync-external appeared BEFORE policy gate in %+v", pivoted.Steps)
			}
		}
	}
	if !foundGate || !foundSync {
		t.Fatalf("expected both policy gate and deliver.sync-external, got %+v", pivoted.Steps)
	}

	// Compiled graph must be a valid acyclic WorkflowGraph.
	g, err := CompileToWorkflowGraph(CompileOptions{
		Dossier:  dossier.TaskDossier{ID: "dos-pivot", Facts: dossier.WorkingFacts{Goal: "Fix 504"}},
		Plan:     pivoted,
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("CompileToWorkflowGraph after replan: %v", err)
	}
	// 1 input + s1 + reply + policy-gate + sync-external = 5 nodes.
	if len(g.Nodes) != 5 {
		t.Fatalf("expected 5 nodes in compiled replanned graph, got %d: %+v", len(g.Nodes), g.Nodes)
	}
}

func TestApplyReplanInsertStepsAndLoopBound(t *testing.T) {
	reg := NewRegistry()
	plan := dossier.ExecutionPlan{
		ID:        "plan-ins",
		DossierID: "dos-ins",
		Revision:  1,
		Steps: []dossier.PlanStep{
			{ID: "s1", BlockID: BlockGatherExternal, Title: "Gather", Enabled: true, Status: dossier.StepDone},
			{ID: "s2", BlockID: BlockImplCode, Title: "Impl", DependsOn: []string{"s1"}, Enabled: true, Status: dossier.StepPending},
		},
	}

	next, err := ApplyReplan(plan, dossier.ReplanDecision{
		Action:      "insert_steps",
		Reason:      "Need root-cause trace before coding",
		InsertAfter: "s1",
		NewSteps: []dossier.PlanStep{
			{BlockID: BlockAnalyzeRoot, Title: "Trace Cause", Goal: "Inspect stack trace"},
		},
	}, reg, PolicyContext{}, time.Now())
	if err != nil {
		t.Fatalf("insert_steps: %v", err)
	}
	if len(next.Steps) != 3 || next.Steps[1].BlockID != BlockAnalyzeRoot {
		t.Fatalf("expected analyze step spliced between s1 and s2, got %+v", next.Steps)
	}
	if len(next.Steps[2].DependsOn) != 1 || next.Steps[2].DependsOn[0] != next.Steps[1].ID {
		t.Fatalf("expected s2 relinked to inserted step %q, got %+v", next.Steps[1].ID, next.Steps[2].DependsOn)
	}

	// Enforce MaxReplansPerRun cap.
	next.ReplanCount = MaxReplansPerRun
	if _, err := ApplyReplan(next, dossier.ReplanDecision{
		Action: "pause_for_human",
		Reason: "Another pivot",
	}, reg, PolicyContext{}, time.Now()); !errors.Is(err, ErrReplanLimitReached) {
		t.Fatalf("expected ErrReplanLimitReached, got %v", err)
	}
}
