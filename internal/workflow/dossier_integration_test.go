package workflow

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
)

func TestWorkflowEngineLiveDossierProjectionAndAutoArchive(t *testing.T) {
	dStore := dossier.Open(t.TempDir())
	reg := blocks.NewRegistry()
	d, err := dStore.Save(dossier.TaskDossier{
		Facts: dossier.WorkingFacts{
			Goal:     "Fix order export 504 timeout",
			TaskKind: dossier.TaskBugfix,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	boundOrder := []string{}
	promptsByNode := map[string]string{}

	var agents *fakeAgentRunner
	agents = newFakeAgentRunner(func(sid, prompt string) (string, agent.Status) {
		mu.Lock()
		boundOrder = append(boundOrder, "send:"+sid)
		for _, s := range agents.Sessions() {
			if s.ID == sid {
				promptsByNode[s.Title] = prompt
			}
		}
		mu.Unlock()

		// Simulate node 1 completing with root-cause output; OnNodeDone auto-archives it
		// before node 2 renders its live prompt!
		if strings.Contains(prompt, "Locate root cause") {
			_, _ = dStore.RecordFact(d.ID, dossier.RecordFactRequest{
				Statement:      "Confirmed full table scan on orders.exported_at",
				Confirmed:      true,
				ProducedByStep: "s1",
			})
			return "Root cause: missing index idx_orders_exported_at", agent.StatusDone
		}
		return "Added migration and regression test", agent.StatusDone
	})

	eng := NewEngine(EngineOptions{
		Agents: agents,
		BindSessionDossier: func(sessionID, dossierID, _, _ string) {
			mu.Lock()
			defer mu.Unlock()
			if dossierID != d.ID {
				t.Errorf("unexpected dossierID %q", dossierID)
			}
			boundOrder = append(boundOrder, "bind:"+sessionID)
		},
		RenderNodePrompt: func(run RunRecord, node config.WorkflowNode, upstream string, _ int) (string, bool) {
			return blocks.RenderLiveNodePrompt(reg, dStore, run.DossierID, node, upstream, nil, nil)
		},
		OnNodeDone: func(run RunRecord, node config.WorkflowNode, st NodeState) {
			blocks.ArchiveNodeOutput(reg, dStore, run.DossierID, node, st.Output, st.GateNote)
		},
	})
	defer eng.Close()

	plan := dossier.ExecutionPlan{
		ID:        "plan-live",
		DossierID: d.ID,
		Steps: []dossier.PlanStep{
			{ID: "s1", BlockID: blocks.BlockAnalyzeRoot, Title: "Analyze", Goal: "Locate root cause", ProviderOverride: agent.Claude, Enabled: true, Status: dossier.StepPending},
			{ID: "s2", BlockID: blocks.BlockImplCode, Title: "Implement", Goal: "Patch query", ProviderOverride: agent.Codex, DependsOn: []string{"s1"}, Enabled: true, Status: dossier.StepPending},
		},
	}
	graph, err := blocks.CompileToWorkflowGraph(blocks.CompileOptions{
		Dossier:            d,
		Plan:               plan,
		Registry:           reg,
		AvailableProviders: []agent.Provider{agent.Claude, agent.Codex},
	})
	if err != nil {
		t.Fatal(err)
	}

	rec, err := eng.Start(context.Background(), RunRequest{
		Graph:       graph,
		Title:       "Fix 504",
		Task:        "Fix order export 504 timeout",
		Cwd:         t.TempDir(),
		Trigger:     "smart_plan",
		DossierID:   d.ID,
		CustomGraph: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	finalRec, err := eng.Wait(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if finalRec.Status != RunDone {
		t.Fatalf("expected RunDone, got %s (%s)", finalRec.Status, finalRec.Error)
	}

	// Verify BindSessionDossier ran BEFORE Send for the first session.
	mu.Lock()
	order := append([]string(nil), boundOrder...)
	implPrompt := promptsByNode["[WF] Implement"]
	mu.Unlock()
	if len(order) < 2 || !strings.HasPrefix(order[0], "bind:") || !strings.HasPrefix(order[1], "send:") {
		t.Fatalf("expected bind before send, got %v", order)
	}

	// Verify downstream node 2 received the LIVE fact & archived root_cause artifact from node 1!
	if !strings.Contains(implPrompt, "Confirmed full table scan on orders.exported_at") {
		t.Fatalf("downstream prompt missing live confirmed fact:\n%s", implPrompt)
	}
	if !strings.Contains(implPrompt, "missing index idx_orders_exported_at") {
		t.Fatalf("downstream prompt missing auto-archived root_cause artifact:\n%s", implPrompt)
	}

	// Verify both root_cause and code_patch artifacts are persisted in the dossier.
	latest, ok, err := dStore.Get(d.ID)
	if err != nil || !ok {
		t.Fatalf("Get dossier: ok=%v err=%v", ok, err)
	}
	if _, ok := latest.LatestArtifact(dossier.ArtifactRootCause); !ok {
		t.Fatalf("expected auto-archived root_cause artifact in dossier")
	}
	if _, ok := latest.LatestArtifact(dossier.ArtifactCodePatch); !ok {
		t.Fatalf("expected auto-archived code_patch artifact in dossier")
	}
}

func TestWorkflowEngineMidFlightReplanPauseAndPivot(t *testing.T) {
	dStore := dossier.Open(t.TempDir())
	reg := blocks.NewRegistry()
	d, err := dStore.Save(dossier.TaskDossier{
		Facts: dossier.WorkingFacts{
			Goal:     "Investigate 504 export timeout",
			TaskKind: dossier.TaskBugfix,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	executedTitles := []string{}
	var eng *Engine

	var agents *fakeAgentRunner
	agents = newFakeAgentRunner(func(sid, prompt string) (string, agent.Status) {
		var title string
		for _, s := range agents.Sessions() {
			if s.ID == sid {
				title = s.Title
			}
		}
		mu.Lock()
		executedTitles = append(executedTitles, title)
		mu.Unlock()

		if title == "[WF] Analyze" {
			// Propose mid-flight pivot BEFORE completing: not a code bug!
			runs := eng.List(10)
			if len(runs) > 0 {
				_ = eng.RequestReplan(runs[0].ID, PendingReplanInfo{
					Action:     "replace_remaining",
					Reason:     "Missing prod DB index, no code edits needed",
					FromNodeID: "s1",
					NewTitles:  []string{"Draft Ops Reply"},
				})
			}
			return "Confirmed missing prod DB index idx_orders_exported_at", agent.StatusDone
		}
		return "Draft reply for DBA + QA", agent.StatusDone
	})

	eng = NewEngine(EngineOptions{
		Agents: agents,
		RenderNodePrompt: func(run RunRecord, node config.WorkflowNode, upstream string, _ int) (string, bool) {
			return blocks.RenderLiveNodePrompt(reg, dStore, run.DossierID, node, upstream, nil, nil)
		},
		OnNodeDone: func(run RunRecord, node config.WorkflowNode, st NodeState) {
			blocks.ArchiveNodeOutput(reg, dStore, run.DossierID, node, st.Output, st.GateNote)
		},
	})
	defer eng.Close()

	plan := dossier.ExecutionPlan{
		ID:        "plan-replan-live",
		DossierID: d.ID,
		Steps: []dossier.PlanStep{
			{ID: "s1", BlockID: blocks.BlockAnalyzeRoot, Title: "Analyze", Goal: "Trace 504", ProviderOverride: agent.Claude, Enabled: true, Status: dossier.StepPending},
			{ID: "s2", BlockID: blocks.BlockImplCode, Title: "Implement", Goal: "Patch code", ProviderOverride: agent.Codex, DependsOn: []string{"s1"}, Enabled: true, Status: dossier.StepPending},
		},
	}
	graph, err := blocks.CompileToWorkflowGraph(blocks.CompileOptions{
		Dossier:            d,
		Plan:               plan,
		Registry:           reg,
		AvailableProviders: []agent.Provider{agent.Claude, agent.Codex},
	})
	if err != nil {
		t.Fatal(err)
	}

	rec, err := eng.Start(context.Background(), RunRequest{
		Graph:       graph,
		Title:       "Fix 504",
		Task:        "Investigate 504 export timeout",
		Cwd:         t.TempDir(),
		Trigger:     "smart_plan",
		DossierID:   d.ID,
		CustomGraph: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait until run pauses in RunWaitingGate with PendingReplan set.
	deadline := time.Now().Add(4 * time.Second)
	var paused RunRecord
	for time.Now().Before(deadline) {
		if cur, ok := eng.Get(rec.ID); ok && cur.Status == RunWaitingGate && cur.PendingReplan != nil {
			paused = cur
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if paused.PendingReplan == nil {
		cur, _ := eng.Get(rec.ID)
		t.Fatalf("expected run paused with PendingReplan, got status=%s pending=%+v", cur.Status, cur.PendingReplan)
	}

	// Verify s2 ("Implement") NEVER started while awaiting replan approval!
	mu.Lock()
	ranBeforePivot := append([]string(nil), executedTitles...)
	mu.Unlock()
	if len(ranBeforePivot) != 1 || ranBeforePivot[0] != "[WF] Analyze" {
		t.Fatalf("expected only Analyze to run before pivot, got %v", ranBeforePivot)
	}

	// Apply the pivot: replace remaining pending steps with deliver.reply-draft!
	plan.Steps[0].Status = dossier.StepDone
	pivoted, err := blocks.ApplyReplan(plan, dossier.ReplanDecision{
		Action:      "replace_remaining",
		Reason:      paused.PendingReplan.Reason,
		InsertAfter: "s1",
		NewSteps: []dossier.PlanStep{
			{BlockID: blocks.BlockDeliverReply, Title: "Draft Ops Reply", Goal: "Summarize DBA index SQL"},
		},
	}, reg, blocks.PolicyContext{}, time.Now())
	if err != nil {
		t.Fatalf("ApplyReplan: %v", err)
	}
	newGraph, err := blocks.CompileToWorkflowGraph(blocks.CompileOptions{
		Dossier:            d,
		Plan:               pivoted,
		Registry:           reg,
		AvailableProviders: []agent.Provider{agent.Claude, agent.Codex},
	})
	if err != nil {
		t.Fatalf("CompileToWorkflowGraph: %v", err)
	}
	if _, err := eng.ApplyReplan(rec.ID, newGraph); err != nil {
		t.Fatalf("eng.ApplyReplan: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	finalRec, err := eng.Wait(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Wait after pivot: %v", err)
	}
	if finalRec.Status != RunDone {
		t.Fatalf("expected RunDone after pivot, got %s (%s)", finalRec.Status, finalRec.Error)
	}

	// Verify execution sequence was strictly Analyze -> Draft Ops Reply (NO re-run of Analyze, NO Implement!).
	mu.Lock()
	ranAll := append([]string(nil), executedTitles...)
	mu.Unlock()
	if len(ranAll) != 2 || ranAll[0] != "[WF] Analyze" || ranAll[1] != "[WF] Draft Ops Reply" {
		t.Fatalf("unexpected executed sequence: %v", ranAll)
	}
}
