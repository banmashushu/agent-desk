package blocks_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	wfengine "agent-desk/internal/workflow"
)

func TestPolicyEnforcesGateDependencyOnParallelAndMultipleExternalWrites(t *testing.T) {
	reg := blocks.NewRegistry()

	// Parallel branch: gate and sync1 & sync2 all depend directly on draft.
	// Policy MUST wire sync1 and sync2 to depend on gate so neither can execute
	// before human approval completes.
	plan := dossier.ExecutionPlan{
		ID: "p-parallel-ext",
		Steps: []dossier.PlanStep{
			{ID: "draft", BlockID: blocks.BlockDeliverReply, Title: "Draft", Enabled: true},
			{ID: "gate", BlockID: blocks.BlockGateConfirm, Title: "Human Gate", DependsOn: []string{"draft"}, Enabled: true},
			{ID: "sync1", BlockID: blocks.BlockDeliverSyncExt, Title: "Sync Jira", DependsOn: []string{"draft"}, Enabled: true},
			{ID: "sync2", BlockID: blocks.BlockDeliverSyncExt, Title: "Sync Slack", DependsOn: []string{"draft"}, Enabled: true},
		},
	}

	enforced := blocks.ApplyPolicies(plan, reg, blocks.PolicyContext{})
	graph, err := blocks.CompileToWorkflowGraph(blocks.CompileOptions{
		Dossier:            dossier.TaskDossier{ID: "dos-ext", Facts: dossier.WorkingFacts{Goal: "Sync updates"}},
		Plan:               enforced,
		Registry:           reg,
		AvailableProviders: []agent.Provider{agent.Claude},
	})
	if err != nil {
		t.Fatalf("CompileToWorkflowGraph: %v", err)
	}

	// Execute with a mock engine (AutoApproveGates=false): run must pause at gate
	// while BOTH sync1 and sync2 remain NodeIdle (never executed before gate approval!).
	runner := &stubBlockAgentRunner{}
	eng := wfengine.NewEngine(wfengine.EngineOptions{Agents: runner})
	defer eng.Close()

	rec, err := eng.Start(context.Background(), wfengine.RunRequest{
		Graph: graph,
		Task:  "Sync updates",
		Cwd:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Poll until gate reaches RunWaitingGate.
	var snap wfengine.RunRecord
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cur, ok := eng.Get(rec.ID); ok {
			if cur.Status == wfengine.RunWaitingGate {
				snap = cur
				break
			}
			if cur.Status.Terminal() {
				t.Fatalf("run terminated without waiting at gate: %+v", cur.Nodes)
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if snap.Status != wfengine.RunWaitingGate {
		cur, _ := eng.Get(rec.ID)
		t.Fatalf("expected RunWaitingGate, got %s", cur.Status)
	}
	if snap.Nodes["sync1"].Status != wfengine.NodeIdle || snap.Nodes["sync2"].Status != wfengine.NodeIdle {
		t.Fatalf("external write executed before gate approval! sync1=%s sync2=%s", snap.Nodes["sync1"].Status, snap.Nodes["sync2"].Status)
	}
}

func TestVerifyFailureSkipsDeliveryEvenWhenDeliverDependsOnImplAndVerify(t *testing.T) {
	reg := blocks.NewRegistry()
	dStore := dossier.NewMemoryStore()
	d, err := dStore.Save(dossier.TaskDossier{
		ID:    "dos-verify-fail",
		Facts: dossier.WorkingFacts{Goal: "Fix checkout bug"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Pre-write an artifact so len(d.ActiveArtifacts()) > 0 to also test RenderLiveNodePrompt.
	if _, err := dStore.WriteArtifact(d.ID, dossier.WriteArtifactRequest{
		Kind:    dossier.ArtifactCodePatch,
		Title:   "Patch",
		Content: "changed checkout.go",
	}); err != nil {
		t.Fatal(err)
	}

	plan := dossier.ExecutionPlan{
		ID: "p-verify-fail",
		Steps: []dossier.PlanStep{
			{ID: "impl", BlockID: blocks.BlockImplCode, Title: "Implement", Enabled: true},
			{ID: "verify", BlockID: blocks.BlockVerifyShell, Title: "Tests", CommandOverride: "go test ./...", DependsOn: []string{"impl"}, Enabled: true},
			// Deliver depends on BOTH impl and verify (classic redundant edge trap!).
			{ID: "deliver", BlockID: blocks.BlockDeliverReply, Title: "Reply", DependsOn: []string{"impl", "verify"}, Enabled: true},
		},
	}

	graph, err := blocks.CompileToWorkflowGraph(blocks.CompileOptions{
		Dossier:            d,
		Plan:               plan,
		Registry:           reg,
		AvailableProviders: []agent.Provider{agent.Claude, agent.Codex},
	})
	if err != nil {
		t.Fatalf("CompileToWorkflowGraph: %v", err)
	}

	// Verify redundant impl -> deliver edge was pruned and verify -> deliver is EdgeOnSuccess.
	var deliverIn []config.WorkflowEdge
	for _, e := range graph.Edges {
		if e.To == "deliver" {
			deliverIn = append(deliverIn, e)
		}
	}
	if len(deliverIn) != 1 || deliverIn[0].From != "verify" || deliverIn[0].Condition != config.EdgeOnSuccess {
		t.Fatalf("expected single EdgeOnSuccess verify->deliver edge, got %+v", deliverIn)
	}

	// Run through workflow.Engine where Shell returns exit 1: deliver MUST be skipped!
	runner := &stubBlockAgentRunner{}
	eng := wfengine.NewEngine(wfengine.EngineOptions{
		Agents: runner,
		Shell: func(_ context.Context, _, _ string, _ []string, onOut func(string)) int {
			onOut("FAIL TestCheckoutRace: exit 1")
			return 1
		},
	})
	defer eng.Close()

	rec, err := eng.Start(context.Background(), wfengine.RunRequest{
		Graph:     graph,
		Task:      "Fix checkout bug",
		Cwd:       t.TempDir(),
		DossierID: d.ID,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final, err := eng.Wait(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if final.Nodes["verify"].Status != wfengine.NodeFailed {
		t.Fatalf("expected verify NodeFailed, got %s", final.Nodes["verify"].Status)
	}
	if final.Nodes["deliver"].Status != wfengine.NodeSkipped {
		t.Fatalf("expected deliver NodeSkipped when verify fails, got %s", final.Nodes["deliver"].Status)
	}

	// Also verify RenderLiveNodePrompt still includes upstream output even when artifacts exist.
	prompt, ok := blocks.RenderLiveNodePrompt(reg, dStore, d.ID, config.WorkflowNode{
		ID:      "deliver",
		Kind:    config.NodeAgent,
		BlockID: blocks.BlockDeliverReply,
	}, "Command failed (exit code 1)\nFAIL TestCheckoutRace", nil, nil)
	if !ok || !strings.Contains(prompt, "exit code 1") || !strings.Contains(prompt, "FAIL TestCheckoutRace") {
		t.Fatalf("expected upstream failure output in RenderLiveNodePrompt even with existing artifacts, got ok=%v:\n%s", ok, prompt)
	}
}

type stubBlockAgentRunner struct {
	mu       sync.Mutex
	seq      int
	sessions []agent.Snapshot
	nextSub  int
	subs     map[int]func()
}

func (r *stubBlockAgentRunner) Providers() []agent.Provider {
	return []agent.Provider{agent.Claude, agent.Codex}
}

func (r *stubBlockAgentRunner) NewSession(req app.NewSessionRequest) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	id := fmt.Sprintf("stub-sess-%d", r.seq)
	r.sessions = append(r.sessions, agent.Snapshot{
		ID:             id,
		Provider:       req.Provider,
		Cwd:            req.Cwd,
		Status:         agent.StatusIdle,
		WorkflowRunID:  req.WorkflowRunID,
		WorkflowNodeID: req.WorkflowNodeID,
	})
	return id, nil
}
func (r *stubBlockAgentRunner) Rename(string, string) error { return nil }
func (r *stubBlockAgentRunner) Send(id, _ string) error {
	r.mu.Lock()
	for i := range r.sessions {
		if r.sessions[i].ID == id {
			r.sessions[i].Status = agent.StatusDone
			r.sessions[i].Items = []agent.Item{{ID: "rep", Kind: agent.ItemAgent, Text: "done"}}
		}
	}
	cbs := make([]func(), 0, len(r.subs))
	for _, fn := range r.subs {
		cbs = append(cbs, fn)
	}
	r.mu.Unlock()
	for _, fn := range cbs {
		go fn()
	}
	return nil
}
func (r *stubBlockAgentRunner) Interrupt(string) error { return nil }
func (r *stubBlockAgentRunner) Close(string) error     { return nil }
func (r *stubBlockAgentRunner) Sessions() []agent.Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]agent.Snapshot, len(r.sessions))
	for i, s := range r.sessions {
		s.Items = append([]agent.Item(nil), s.Items...)
		out[i] = s
	}
	return out
}
func (r *stubBlockAgentRunner) Subscribe(fn func()) func() {
	r.mu.Lock()
	if r.subs == nil {
		r.subs = make(map[int]func())
	}
	r.nextSub++
	id := r.nextSub
	r.subs[id] = fn
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.subs, id)
		r.mu.Unlock()
	}
}
