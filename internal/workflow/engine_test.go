package workflow

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
)

type fakeAgentRunner struct {
	mu       sync.Mutex
	sessions map[string]*agent.Snapshot
	requests []app.NewSessionRequest
	prompts  []string
	subs     map[int]func()
	nextSub  int
	nextID   int
	replyFn  func(sessionID, prompt string) (string, agent.Status)
}

func newFakeAgentRunner(replyFn func(sessionID, prompt string) (string, agent.Status)) *fakeAgentRunner {
	return &fakeAgentRunner{
		sessions: map[string]*agent.Snapshot{},
		subs:     map[int]func(){},
		replyFn:  replyFn,
	}
}

func (f *fakeAgentRunner) Providers() []agent.Provider {
	return []agent.Provider{agent.Claude, agent.Codex, "zcode"}
}

func (f *fakeAgentRunner) NewSession(req app.NewSessionRequest) (string, error) {
	f.mu.Lock()
	f.nextID++
	id := "s-" + string(rune('a'+f.nextID-1))
	f.requests = append(f.requests, req)
	cwd := req.Cwd
	if req.Worktree {
		cwd = filepath.Join("/wt", id)
	}
	f.sessions[id] = &agent.Snapshot{
		ID:       id,
		Provider: req.Provider,
		Cwd:      cwd,
		Status:   agent.StatusIdle,
	}
	f.mu.Unlock()
	return id, nil
}

func (f *fakeAgentRunner) Rename(sessionID, title string) error {
	f.mu.Lock()
	if s := f.sessions[sessionID]; s != nil {
		s.Title = title
	}
	f.mu.Unlock()
	return nil
}

func (f *fakeAgentRunner) Send(sessionID, text string) error {
	f.mu.Lock()
	f.prompts = append(f.prompts, text)
	s := f.sessions[sessionID]
	if s != nil {
		s.Status = agent.StatusWorking
	}
	f.mu.Unlock()
	f.notify()

	reply := "ok"
	st := agent.StatusDone
	if f.replyFn != nil {
		reply, st = f.replyFn(sessionID, text)
	}
	f.mu.Lock()
	if s := f.sessions[sessionID]; s != nil {
		s.Items = append(s.Items, agent.Item{
			ID:   "msg",
			Kind: agent.ItemAgent,
			Text: reply,
		})
		s.Status = st
	}
	f.mu.Unlock()
	f.notify()
	return nil
}

func (f *fakeAgentRunner) Interrupt(sessionID string) error {
	f.mu.Lock()
	if s := f.sessions[sessionID]; s != nil {
		s.Status = agent.StatusInterrupted
	}
	f.mu.Unlock()
	f.notify()
	return nil
}

func (f *fakeAgentRunner) Sessions() []agent.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]agent.Snapshot, 0, len(f.sessions))
	for _, s := range f.sessions {
		cp := *s
		cp.Items = slices.Clone(s.Items)
		out = append(out, cp)
	}
	return out
}

func (f *fakeAgentRunner) Subscribe(fn func()) func() {
	f.mu.Lock()
	f.nextSub++
	id := f.nextSub
	f.subs[id] = fn
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		delete(f.subs, id)
		f.mu.Unlock()
	}
}

func (f *fakeAgentRunner) notify() {
	f.mu.Lock()
	fns := make([]func(), 0, len(f.subs))
	for _, fn := range f.subs {
		fns = append(fns, fn)
	}
	f.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

type fakeWorktrees struct {
	mu      sync.Mutex
	created []string
}

func (w *fakeWorktrees) Create(_ context.Context, dir, title string) (gitx.Worktree, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	wtPath := filepath.Join(dir, ".wt", "run-1")
	w.created = append(w.created, wtPath)
	return gitx.Worktree{Repo: dir, Path: wtPath, Cwd: wtPath, Branch: "wf/" + title}, nil
}

func TestEngineTestFixLoopAndWorktreeIsolation(t *testing.T) {
	// Style 1 loop: impl -> test --(fail)--> fix --(loop:3)--> test, test --(ok)--> review.
	// Shell fails twice, succeeds on attempt 3.
	var testRuns atomic.Int32
	var fixPrompts []string
	var promptsMu sync.Mutex

	agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
		promptsMu.Lock()
		fixPrompts = append(fixPrompts, prompt)
		promptsMu.Unlock()
		return "patched issue", agent.StatusDone
	})
	wts := &fakeWorktrees{}
	store, err := OpenRunStore(filepath.Join(t.TempDir(), "workflow-runs.json"))
	if err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(EngineOptions{
		Agents:    agents,
		Worktrees: wts,
		Store:     store,
		Shell: func(_ context.Context, cwd, cmd string, _ []string, onLine func(string)) int {
			if !strings.Contains(cwd, ".wt") {
				t.Errorf("expected shell to execute inside run worktree, got cwd=%q", cwd)
			}
			n := testRuns.Add(1)
			if n < 3 {
				onLine("FAIL: TestBroken")
				return 1
			}
			onLine("PASS: all tests green")
			return 0
		},
	})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:       "dev-loop",
		Name:     "Dev Loop",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "start", Kind: config.NodeInput, Title: "Task"},
			{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "claude", Permission: "edit", Prompt: "Implement: {{task}}"},
			{ID: "test", Kind: config.NodeShell, Title: "Test", Command: "go test ./..."},
			{ID: "fix", Kind: config.NodeAgent, Title: "Fix", Provider: "zcode", Permission: "edit", Prompt: "Iter {{iteration}} exit {{exit_code}}: {{upstream}}"},
			{ID: "review", Kind: config.NodeAgent, Title: "Review", Provider: "codex", Permission: "plan", Prompt: "Review: {{upstream}}"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "start", To: "impl"},
			{ID: "e2", From: "impl", To: "test"},
			{ID: "e3", From: "test", To: "fix", Condition: config.EdgeOnFailure},
			{ID: "e4", From: "fix", To: "test", Loop: true, MaxIterations: 3},
			{ID: "e5", From: "test", To: "review", Condition: config.EdgeOnSuccess},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	started, err := eng.Start(ctx, RunRequest{
		Graph:   graph,
		Task:    "add feature X",
		Cwd:     "/repo",
		Trigger: "cli",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil {
		t.Fatalf("Wait: %v (status=%s loops=%v nodes=%+v)", err, final.Status, final.LoopCounts, formatNodes(final.Nodes))
	}
	if final.Status != RunDone {
		t.Fatalf("final status = %s (err=%q), want done", final.Status, final.Error)
	}
	if final.WorktreeDir == "" || len(wts.created) != 1 {
		t.Fatalf("expected 1 run-level worktree, got dir=%q created=%v", final.WorktreeDir, wts.created)
	}
	if final.Nodes["test"].Attempts != 3 || final.Nodes["test"].Status != NodeDone {
		t.Fatalf("test node = %+v, want 3 attempts & done", final.Nodes["test"])
	}
	if final.Nodes["fix"].Attempts != 2 || final.Nodes["fix"].Status != NodeDone {
		t.Fatalf("fix node = %+v, want 2 attempts & done", final.Nodes["fix"])
	}
	if final.Nodes["review"].Attempts != 1 || final.Nodes["review"].Status != NodeDone {
		t.Fatalf("review node = %+v, want 1 attempt & done", final.Nodes["review"])
	}
	// Fix node should have reused the SAME session across both retry iterations!
	if len(agents.requests) != 3 { // impl + fix (reused!) + review
		t.Fatalf("expected 3 agent sessions total (reusing fix session on retry), got %d", len(agents.requests))
	}
	// Verify persisted in RunStore.
	reloaded, err := OpenRunStore(store.path)
	if err != nil {
		t.Fatal(err)
	}
	if rec, ok := reloaded.Get(final.ID); !ok || rec.Status != RunDone {
		t.Fatalf("reloaded run = (%+v, %v), want done", rec, ok)
	}
}

func TestEngineDirectBackLoopCapsAtMaxIterations(t *testing.T) {
	// Style 2 loop (CI Auto-Fix): start -> fix -> verify --(fail, loop:2)--> fix, verify --(ok)--> summary.
	var verifyRuns atomic.Int32
	agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
		return "attempted fix", agent.StatusDone
	})
	eng := NewEngine(EngineOptions{
		Agents: agents,
		Shell: func(_ context.Context, _, _ string, _ []string, onLine func(string)) int {
			verifyRuns.Add(1)
			onLine("still broken")
			return 2
		},
	})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "ci-fix",
		Name: "CI Auto-Fix",
		Nodes: []config.WorkflowNode{
			{ID: "start", Kind: config.NodeInput, Title: "CI Log"},
			{ID: "fix", Kind: config.NodeAgent, Title: "Fix", Provider: "claude", Prompt: "Attempt {{iteration}}: {{upstream}}"},
			{ID: "verify", Kind: config.NodeShell, Title: "Verify", Command: "go test ./..."},
			{ID: "summary", Kind: config.NodeAgent, Title: "Summary", Provider: "codex", Prompt: "Summarize"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "c1", From: "start", To: "fix"},
			{ID: "c2", From: "fix", To: "verify"},
			{ID: "c3", From: "verify", To: "fix", Condition: config.EdgeOnFailure, Loop: true, MaxIterations: 2},
			{ID: "c4", From: "verify", To: "summary", Condition: config.EdgeOnSuccess},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	started, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "CI failed", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil {
		t.Fatalf("Wait: %v (status=%s loops=%v nodes=%+v)", err, final.Status, final.LoopCounts, formatNodes(final.Nodes))
	}
	if final.Status != RunFailed {
		t.Fatalf("final status = %s, want failed after exhausting retries", final.Status)
	}
	if final.Nodes["fix"].Attempts != 3 || final.Nodes["verify"].Attempts != 3 {
		t.Fatalf("attempts fix=%d verify=%d, want 3 each (1 initial + 2 retries)",
			final.Nodes["fix"].Attempts, final.Nodes["verify"].Attempts)
	}
	if final.Nodes["summary"].Status != NodeSkipped {
		t.Fatalf("summary status = %s, want skipped", final.Nodes["summary"].Status)
	}
}

func TestEngineHumanGateAndPerNodeWorktrees(t *testing.T) {
	agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
		return "proposal ready", agent.StatusDone
	})
	eng := NewEngine(EngineOptions{Agents: agents})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "parallel-gate",
		Name: "Parallel Gate",
		Nodes: []config.WorkflowNode{
			{ID: "start", Kind: config.NodeInput, Title: "Topic"},
			{ID: "a", Kind: config.NodeAgent, Title: "Agent A", Provider: "claude", Worktree: true},
			{ID: "b", Kind: config.NodeAgent, Title: "Agent B", Provider: "codex", Worktree: true},
			{ID: "gate", Kind: config.NodeGate, Title: "Approve"},
			{ID: "exec", Kind: config.NodeAgent, Title: "Execute", Provider: "claude"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "start", To: "a"},
			{ID: "e2", From: "start", To: "b"},
			{ID: "e3", From: "a", To: "gate"},
			{ID: "e4", From: "b", To: "gate"},
			{ID: "e5", From: "gate", To: "exec"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Interactive mode pauses at Gate.
	started, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "design", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rec, _ := eng.Get(started.ID)
		if rec.Status == RunWaitingGate {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	rec, _ := eng.Get(started.ID)
	if rec.Status != RunWaitingGate || rec.Nodes["gate"].Status != NodeWaitingGate {
		t.Fatalf("expected waiting_gate, got status=%s gate=%+v", rec.Status, rec.Nodes["gate"])
	}
	// Parallel nodes A and B each requested their own worktree.
	wtCount := 0
	for _, req := range agents.requests {
		if req.Worktree {
			wtCount++
		}
	}
	if wtCount != 2 {
		t.Fatalf("expected 2 per-node worktree requests, got %d", wtCount)
	}

	if err := eng.ApproveGate(started.ID, "gate", "ship option B"); err != nil {
		t.Fatalf("ApproveGate: %v", err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil {
		t.Fatalf("Wait: %v (status=%s loops=%v nodes=%+v)", err, final.Status, final.LoopCounts, formatNodes(final.Nodes))
	}
	if final.Status != RunDone || final.Nodes["exec"].Status != NodeDone {
		t.Fatalf("final = %s exec=%+v, want done", final.Status, final.Nodes["exec"])
	}

	// Headless mode auto-approves Gate without blocking.
	headless, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "design", Cwd: "/repo", AutoApproveGates: true})
	if err != nil {
		t.Fatal(err)
	}
	hFinal, err := eng.Wait(ctx, headless.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hFinal.Status != RunDone {
		t.Fatalf("headless run status = %s, want done", hFinal.Status)
	}
}

func TestEngineConcurrentRunsOfSameTemplateTagSessionsAndDelete(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "workflow-runs.json")
	st, err := OpenRunStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
		return "done: " + prompt, agent.StatusDone
	})
	eng := NewEngine(EngineOptions{Agents: agents, Store: st})
	defer eng.Close()

	tpl := config.WorkflowGraph{
		ID:   "tpl-multi",
		Name: "Multi Run Template",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Input"},
			{ID: "work", Kind: config.NodeAgent, Title: "Worker", Provider: "codex"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "work"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	r1, err := eng.Start(ctx, RunRequest{Graph: tpl, Task: "task alpha", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := eng.Start(ctx, RunRequest{Graph: tpl, Task: "task beta", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if r1.ID == r2.ID {
		t.Fatalf("expected distinct run IDs, both got %q", r1.ID)
	}

	f1, err := eng.Wait(ctx, r1.ID)
	if err != nil || f1.Status != RunDone {
		t.Fatalf("r1 = %s, err = %v", f1.Status, err)
	}
	f2, err := eng.Wait(ctx, r2.ID)
	if err != nil || f2.Status != RunDone {
		t.Fatalf("r2 = %s, err = %v", f2.Status, err)
	}

	// Verify both node sessions were tagged with their owning WorkflowRunID and WorkflowNodeID.
	seenRuns := map[string]bool{}
	agents.mu.Lock()
	for _, req := range agents.requests {
		if req.WorkflowRunID == "" || req.WorkflowNodeID != "work" {
			t.Errorf("expected WorkflowRunID and WorkflowNodeID=work, got %+v", req)
		}
		seenRuns[req.WorkflowRunID] = true
	}
	agents.mu.Unlock()
	if !seenRuns[r1.ID] || !seenRuns[r2.ID] {
		t.Fatalf("seen WorkflowRunIDs = %v, want %q and %q", seenRuns, r1.ID, r2.ID)
	}

	if err := eng.DeleteRun(r1.ID); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
	if _, ok := eng.Get(r1.ID); ok {
		t.Fatal("deleted run still present")
	}
	if _, ok := eng.Get(r2.ID); !ok {
		t.Fatal("other run was unexpectedly deleted")
	}
}

func TestRunStoreRecoversStaleNonTerminalRunsOnRestart(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "workflow-runs.json")
	st, err := OpenRunStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	stale := RunRecord{
		ID:     "run-stale",
		Status: RunRunning,
		Nodes: map[string]*NodeState{
			"a": {NodeID: "a", Status: NodeDone},
			"b": {NodeID: "b", Status: NodeRunning},
			"c": {NodeID: "c", Status: NodeWaitingGate},
		},
	}
	if err := st.Save(stale); err != nil {
		t.Fatal(err)
	}

	reloaded, err := OpenRunStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reloaded.Get("run-stale")
	if !ok {
		t.Fatal("expected run-stale after reload")
	}
	if got.Status != RunStopped {
		t.Fatalf("reloaded stale status = %s, want stopped", got.Status)
	}
	if got.Nodes["a"].Status != NodeDone || got.Nodes["b"].Status != NodeSkipped || got.Nodes["c"].Status != NodeSkipped {
		t.Fatalf("unexpected reloaded node states: %+v", formatNodes(got.Nodes))
	}
}

func TestEngineRetryFromFailedPreservesCompletedNodesAndClearFinished(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "workflow-runs.json")
	st, err := OpenRunStore(storePath)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	callsByTitle := map[string]int{}
	failStep2 := true
	agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(prompt, "STEP1"):
			callsByTitle["step1"]++
			return "step1-artifact", agent.StatusDone
		case strings.HasPrefix(prompt, "STEP2"):
			callsByTitle["step2"]++
			if failStep2 {
				return "transient error", agent.StatusFailed
			}
			return "step2-recovered: " + prompt, agent.StatusDone
		default:
			callsByTitle["step3"]++
			return "step3-final: " + prompt, agent.StatusDone
		}
	})

	eng := NewEngine(EngineOptions{Agents: agents, Store: st})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "tpl-retry",
		Name: "Retry Flow",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Input"},
			{ID: "s1", Kind: config.NodeAgent, Title: "Step 1", Provider: "codex", Prompt: "STEP1 {{task}}"},
			{ID: "s2", Kind: config.NodeAgent, Title: "Step 2", Provider: "codex", Prompt: "STEP2 {{upstream}}"},
			{ID: "s3", Kind: config.NodeAgent, Title: "Step 3", Provider: "codex", Prompt: "STEP3 {{upstream}}"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "s1"},
			{ID: "e2", From: "s1", To: "s2"},
			{ID: "e3", From: "s2", To: "s3"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Run 1 fails at Step 2; Step 1 succeeded and Step 3 was skipped.
	r1, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "ship it", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	f1, err := eng.Wait(ctx, r1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if f1.Status != RunFailed || f1.Nodes["s1"].Status != NodeDone || f1.Nodes["s2"].Status != NodeFailed || f1.Nodes["s3"].Status != NodeSkipped {
		t.Fatalf("unexpected first run: status=%s nodes=%+v", f1.Status, formatNodes(f1.Nodes))
	}

	// Retry from failed node: Step 1 MUST NOT re-run; Step 2 recovers with Step 1's output and unlocks Step 3.
	mu.Lock()
	failStep2 = false
	mu.Unlock()
	r2, err := eng.RetryFromFailed(ctx, r1.ID, "", nil)
	if err != nil {
		t.Fatalf("RetryFromFailed: %v", err)
	}
	if r2.ID != r1.ID {
		t.Fatalf("expected in-place retry to keep run ID %q, got %q", r1.ID, r2.ID)
	}
	f2, err := eng.Wait(ctx, r2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if f2.Status != RunDone || f2.Nodes["s1"].Status != NodeDone || f2.Nodes["s2"].Status != NodeDone || f2.Nodes["s3"].Status != NodeDone {
		t.Fatalf("unexpected retry run: status=%s nodes=%+v", f2.Status, formatNodes(f2.Nodes))
	}
	if len(eng.List(10)) != 1 {
		t.Fatalf("expected 1 run in history after in-place retry, got %d", len(eng.List(10)))
	}
	if f2.Nodes["s2"].Attempts != 2 {
		t.Fatalf("expected s2 Attempts=2 after retry, got %d", f2.Nodes["s2"].Attempts)
	}
	if !strings.Contains(f2.Nodes["s2"].Output, "step1-artifact") {
		t.Fatalf("expected s2 retry to receive preserved step1 output, got %q", f2.Nodes["s2"].Output)
	}
	mu.Lock()
	c1, c2, c3 := callsByTitle["step1"], callsByTitle["step2"], callsByTitle["step3"]
	mu.Unlock()
	if c1 != 1 || c2 != 2 || c3 != 1 {
		t.Fatalf("call counts = (s1:%d, s2:%d, s3:%d), want (1, 2, 1)", c1, c2, c3)
	}

	// ClearFinishedRuns clears the single terminal resumed run.
	cleared, err := eng.ClearFinishedRuns()
	if err != nil {
		t.Fatalf("ClearFinishedRuns: %v", err)
	}
	if cleared != 1 || len(eng.List(10)) != 0 {
		t.Fatalf("cleared=%d remaining=%d, want 1 and 0", cleared, len(eng.List(10)))
	}
}

type trackingWorktrees struct {
	mu      sync.Mutex
	seq     int
	removed []gitx.Worktree
}

func (w *trackingWorktrees) Create(_ context.Context, dir, title string) (gitx.Worktree, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	wtPath := filepath.Join(dir, ".wt", fmt.Sprintf("run-%d", w.seq))
	if err := os.MkdirAll(wtPath, 0o700); err != nil {
		return gitx.Worktree{}, err
	}
	return gitx.Worktree{
		Repo:         dir,
		Path:         wtPath,
		Cwd:          wtPath,
		Branch:       fmt.Sprintf("wf/%s-%d", title, w.seq),
		CarriedDirty: true,
	}, nil
}

func (w *trackingWorktrees) Remove(_ context.Context, wt gitx.Worktree) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.removed = append(w.removed, wt)
	return nil
}

func (w *trackingWorktrees) removedList() []gitx.Worktree {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]gitx.Worktree, len(w.removed))
	copy(out, w.removed)
	return out
}

func TestEngineDeleteAndClearRemovesUnreferencedWorktrees(t *testing.T) {
	repoDir := t.TempDir()
	storePath := filepath.Join(t.TempDir(), "workflow-runs.json")
	st, err := OpenRunStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	wts := &trackingWorktrees{}
	failFirst := true
	var mu sync.Mutex
	agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
		mu.Lock()
		shouldFail := failFirst
		failFirst = false
		mu.Unlock()
		if shouldFail {
			return "boom", agent.StatusFailed
		}
		return "ok", agent.StatusDone
	})
	eng := NewEngine(EngineOptions{Agents: agents, Worktrees: wts, Store: st})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:       "wt-clean",
		Name:     "wt",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "In"},
			{ID: "w", Kind: config.NodeAgent, Title: "Work", Provider: "codex"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "w"}},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Run 1 fails inside worktree run-1; RetryFromFailed resumes in-place and reuses that same worktree.
	r1, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "t1", Cwd: repoDir, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	f1, err := eng.Wait(ctx, r1.ID)
	if err != nil || f1.Status != RunFailed {
		t.Fatalf("r1 = %s, err = %v", f1.Status, err)
	}
	r2, err := eng.RetryFromFailed(ctx, r1.ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r2.ID != r1.ID {
		t.Fatalf("expected in-place retry run ID %q, got %q", r1.ID, r2.ID)
	}
	f2, err := eng.Wait(ctx, r2.ID)
	if err != nil || f2.Status != RunDone {
		t.Fatalf("r2 = %s, err = %v", f2.Status, err)
	}
	if f2.WorktreePath != f1.WorktreePath {
		t.Fatalf("expected retry to reuse worktree %q, got %q", f1.WorktreePath, f2.WorktreePath)
	}

	// Persist a legacy sibling record referencing the same worktree to verify
	// reference-counted cleanup still protects shared worktrees.
	sibling := f2.Clone()
	sibling.ID = "run-shared-sibling"
	if err := st.Save(sibling); err != nil {
		t.Fatal(err)
	}
	if err := eng.DeleteRun(sibling.ID); err != nil {
		t.Fatal(err)
	}
	if got := wts.removedList(); len(got) != 0 {
		t.Fatalf("shared worktree removed prematurely while r2 still exists: %+v", got)
	}

	// Deleting r2 now removes the worktree with exact Repo, Path, Branch, and CarriedDirty.
	if err := eng.DeleteRun(r2.ID); err != nil {
		t.Fatal(err)
	}
	got := wts.removedList()
	if len(got) != 1 || got[0].Path != f1.WorktreePath || got[0].Repo != repoDir || got[0].Branch != f1.WorktreeRef || !got[0].CarriedDirty {
		t.Fatalf("unexpected removed worktree: %+v", got)
	}

	// 2. ClearFinishedRuns cleans up finished runs' worktrees while keeping active runs' worktrees.
	gateGraph := config.WorkflowGraph{
		ID:       "wt-gate",
		Name:     "gate",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "In"},
			{ID: "g", Kind: config.NodeGate, Title: "Wait"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "g"}},
	}
	activeRun, err := eng.Start(ctx, RunRequest{Graph: gateGraph, Task: "keep active", Cwd: repoDir, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	doneRun, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "clear me", Cwd: repoDir, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	doneFinal, err := eng.Wait(ctx, doneRun.ID)
	if err != nil || doneFinal.Status != RunDone {
		t.Fatalf("doneRun = %s, err = %v", doneFinal.Status, err)
	}
	// Also test legacy persisted record that only had WorktreeDir + Cwd.
	legacyWT := filepath.Join(repoDir, ".wt", "legacy")
	if err := st.Save(RunRecord{
		ID:          "legacy-1",
		Cwd:         repoDir,
		WorktreeDir: legacyWT,
		WorktreeRef: "wf/legacy",
		Status:      RunStopped,
	}); err != nil {
		t.Fatal(err)
	}

	cleared, err := eng.ClearFinishedRuns()
	if err != nil {
		t.Fatal(err)
	}
	if cleared != 2 {
		t.Fatalf("cleared = %d, want 2", cleared)
	}
	removedPaths := map[string]bool{}
	for _, wt := range wts.removedList() {
		removedPaths[wt.Path] = true
	}
	if !removedPaths[doneFinal.WorktreePath] || !removedPaths[legacyWT] {
		t.Fatalf("expected both finished and legacy worktrees removed, got %+v", wts.removedList())
	}
	if removedPaths[activeRun.WorktreePath] {
		t.Fatalf("active run worktree %q was unexpectedly removed", activeRun.WorktreePath)
	}
}

func initTestGitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-q", "-b", "main")
	// Keep LF line endings across platforms (Windows runners default to core.autocrlf=true).
	runGit("config", "core.autocrlf", "false")
	for name, content := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", ".")
	runGit("commit", "-q", "-m", "initial")
	return dir
}

func TestEngineParallelNodeWorktreesUnderRunWorktreeAutoMergeAndCleanup(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	repoDir := initTestGitRepo(t, map[string]string{"base.txt": "base\n"})
	wtRoot := filepath.Join(t.TempDir(), "worktrees")
	wts := &gitx.Worktrees{Git: gitx.Git{Path: gitPath}, Root: wtRoot}
	st, err := OpenRunStore(filepath.Join(t.TempDir(), "workflow-runs.json"))
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	sessionCwds := map[string]string{}
	var verifyPrompt string
	var verifySawFiles []string

	agents := newFakeAgentRunner(func(sid, prompt string) (string, agent.Status) {
		mu.Lock()
		cwd := sessionCwds[sid]
		mu.Unlock()
		switch {
		case strings.HasPrefix(prompt, "SETUP"):
			if err := os.WriteFile(filepath.Join(cwd, "shared.txt"), []byte("from-setup\n"), 0o600); err != nil {
				return err.Error(), agent.StatusFailed
			}
			return "setup wrote shared.txt", agent.StatusDone
		case strings.HasPrefix(prompt, "BRANCH_A"):
			got, err := os.ReadFile(filepath.Join(cwd, "shared.txt"))
			if err != nil || string(got) != "from-setup\n" {
				return fmt.Sprintf("missing carried shared.txt: %q err=%v", string(got), err), agent.StatusFailed
			}
			if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("from-A\n"), 0o600); err != nil {
				return err.Error(), agent.StatusFailed
			}
			return "branch A implemented a.txt", agent.StatusDone
		case strings.HasPrefix(prompt, "BRANCH_B"):
			got, err := os.ReadFile(filepath.Join(cwd, "shared.txt"))
			if err != nil || string(got) != "from-setup\n" {
				return fmt.Sprintf("missing carried shared.txt: %q err=%v", string(got), err), agent.StatusFailed
			}
			if err := os.WriteFile(filepath.Join(cwd, "b.txt"), []byte("from-B\n"), 0o600); err != nil {
				return err.Error(), agent.StatusFailed
			}
			return "branch B implemented b.txt", agent.StatusDone
		case strings.HasPrefix(prompt, "VERIFY"):
			mu.Lock()
			verifyPrompt = prompt
			for _, name := range []string{"shared.txt", "a.txt", "b.txt"} {
				if raw, err := os.ReadFile(filepath.Join(cwd, name)); err == nil {
					verifySawFiles = append(verifySawFiles, name+"="+strings.TrimSpace(string(raw)))
				}
			}
			mu.Unlock()
			return "verified merged workspace", agent.StatusDone
		default:
			return "unexpected prompt: " + prompt, agent.StatusFailed
		}
	})
	// Record each spawned session's Cwd so the fake handler can write into it.
	origAgents := &cwdCapturingRunner{fakeAgentRunner: agents, onNew: func(id, cwd string) {
		mu.Lock()
		sessionCwds[id] = cwd
		mu.Unlock()
	}}

	eng := NewEngine(EngineOptions{Agents: origAgents, Worktrees: wts, Store: st})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:       "parallel-merge",
		Name:     "Parallel Merge",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "setup", Kind: config.NodeAgent, Title: "Setup", Provider: "codex", Prompt: "SETUP {{task}}"},
			{ID: "a", Kind: config.NodeAgent, Title: "Branch A", Provider: "codex", Worktree: true, Prompt: "BRANCH_A {{upstream}}"},
			{ID: "b", Kind: config.NodeAgent, Title: "Branch B", Provider: "claude", Worktree: true, Prompt: "BRANCH_B {{upstream}}"},
			{ID: "verify", Kind: config.NodeAgent, Title: "Verify", Provider: "codex", Prompt: "VERIFY\n{{upstream}}"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "setup"},
			{ID: "e2", From: "setup", To: "a"},
			{ID: "e3", From: "setup", To: "b"},
			{ID: "e4", From: "a", To: "verify"},
			{ID: "e5", From: "b", To: "verify"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	started, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "parallel feature", Cwd: repoDir, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if final.Status != RunDone {
		t.Fatalf("final status = %s err=%q nodes=%+v", final.Status, final.Error, formatNodes(final.Nodes))
	}

	stA, stB := final.Nodes["a"], final.Nodes["b"]
	if stA.WorktreePath == "" || stB.WorktreePath == "" || stA.WorktreePath == stB.WorktreePath || stA.WorktreePath == final.WorktreePath {
		t.Fatalf("expected distinct isolated worktrees: run=%q a=%q b=%q", final.WorktreePath, stA.WorktreePath, stB.WorktreePath)
	}
	if !stA.WorktreeMerged || stA.WorktreeMergeFiles != 1 || !stB.WorktreeMerged || stB.WorktreeMergeFiles != 1 {
		t.Fatalf("expected both parallel worktrees merged cleanly: a=%+v b=%+v", stA, stB)
	}

	mu.Lock()
	saw := slices.Clone(verifySawFiles)
	vp := verifyPrompt
	mu.Unlock()
	if len(saw) != 3 {
		t.Fatalf("verify node saw %v, want shared.txt, a.txt, and b.txt all merged into run worktree", saw)
	}
	if !strings.Contains(vp, "Isolated worktree merged into workflow workspace") {
		t.Fatalf("expected merge summary in verify prompt, got:\n%s", vp)
	}

	// Deleting the run must clean up BOTH per-node worktrees AND the run worktree on disk.
	if err := eng.DeleteRun(final.ID); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
	for _, p := range []string{stA.WorktreePath, stB.WorktreePath, final.WorktreePath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("worktree %q still exists after DeleteRun (err=%v)", p, err)
		}
	}
}

func TestEngineParallelNodeWorktreesConflictPreservesBothAndSurfacesDiff(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	repoDir := initTestGitRepo(t, map[string]string{"conflict.txt": "line1\noriginal\nline3\n"})
	wtRoot := filepath.Join(t.TempDir(), "worktrees")
	wts := &gitx.Worktrees{Git: gitx.Git{Path: gitPath}, Root: wtRoot}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var mu sync.Mutex
	sessionCwds := map[string]string{}
	var reconcilePrompt string
	var reconcileFile string

	// Wait until both parallel branches have created their isolated worktrees
	// and entered execution before either finishes and merges into the run
	// worktree; otherwise the slower branch can carry the faster branch's
	// merged edit via CarryDirty and avoid the intended merge conflict.
	bothStarted := make(chan struct{})
	var startedCount atomic.Int32
	waitBothBranchesStarted := func() bool {
		if startedCount.Add(1) == 2 {
			close(bothStarted)
			return true
		}
		select {
		case <-bothStarted:
			return true
		case <-ctx.Done():
			return false
		}
	}

	agents := newFakeAgentRunner(func(sid, prompt string) (string, agent.Status) {
		mu.Lock()
		cwd := sessionCwds[sid]
		mu.Unlock()
		switch {
		case strings.HasPrefix(prompt, "EDIT_A"):
			if !waitBothBranchesStarted() {
				return "timed out waiting for parallel branch B", agent.StatusFailed
			}
			if err := os.WriteFile(filepath.Join(cwd, "conflict.txt"), []byte("line1\nfrom-A\nline3\n"), 0o600); err != nil {
				return err.Error(), agent.StatusFailed
			}
			return "edited conflict.txt to from-A", agent.StatusDone
		case strings.HasPrefix(prompt, "EDIT_B"):
			if !waitBothBranchesStarted() {
				return "timed out waiting for parallel branch A", agent.StatusFailed
			}
			if err := os.WriteFile(filepath.Join(cwd, "conflict.txt"), []byte("line1\nfrom-B\nline3\n"), 0o600); err != nil {
				return err.Error(), agent.StatusFailed
			}
			return "edited conflict.txt to from-B", agent.StatusDone
		case strings.HasPrefix(prompt, "RECONCILE"):
			raw, _ := os.ReadFile(filepath.Join(cwd, "conflict.txt"))
			mu.Lock()
			reconcilePrompt = prompt
			reconcileFile = string(raw)
			mu.Unlock()
			return "reconciled", agent.StatusDone
		default:
			return "unexpected: " + prompt, agent.StatusFailed
		}
	})
	runner := &cwdCapturingRunner{fakeAgentRunner: agents, onNew: func(id, cwd string) {
		mu.Lock()
		sessionCwds[id] = cwd
		mu.Unlock()
	}}

	eng := NewEngine(EngineOptions{Agents: runner, Worktrees: wts})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:       "parallel-conflict",
		Name:     "Parallel Conflict",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "a", Kind: config.NodeAgent, Title: "Branch A", Provider: "codex", Worktree: true, Prompt: "EDIT_A"},
			{ID: "b", Kind: config.NodeAgent, Title: "Branch B", Provider: "claude", Worktree: true, Prompt: "EDIT_B"},
			{ID: "rec", Kind: config.NodeAgent, Title: "Reconcile", Provider: "codex", Prompt: "RECONCILE\n{{upstream}}"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "a"},
			{ID: "e2", From: "in", To: "b"},
			{ID: "e3", From: "a", To: "rec"},
			{ID: "e4", From: "b", To: "rec"},
		},
	}

	started, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "conflict test", Cwd: repoDir, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if final.Status != RunDone {
		t.Fatalf("final status = %s err=%q", final.Status, final.Error)
	}

	stA, stB := final.Nodes["a"], final.Nodes["b"]
	mergedCount := 0
	conflictCount := 0
	for _, st := range []*NodeState{stA, stB} {
		if st.WorktreeMerged {
			mergedCount++
		}
		if st.WorktreeMergeErr != "" && st.WorktreeMergeConflict != "" {
			conflictCount++
		}
	}
	if mergedCount != 1 || conflictCount != 1 {
		t.Fatalf("expected 1 merged + 1 conflict, got a=%+v b=%+v", stA, stB)
	}

	mu.Lock()
	rp, rf := reconcilePrompt, reconcileFile
	mu.Unlock()
	if !strings.Contains(rp, "Isolated worktree merge conflict") || !strings.Contains(rp, "```diff") {
		t.Fatalf("expected conflict metadata and diff in reconcile prompt, got:\n%s", rp)
	}
	if rf != "line1\nfrom-A\nline3\n" && rf != "line1\nfrom-B\nline3\n" {
		t.Fatalf("run worktree conflict.txt should cleanly hold first merged branch without corruption, got %q", rf)
	}

	_ = eng.DeleteRun(final.ID)
}

type cwdCapturingRunner struct {
	*fakeAgentRunner
	onNew func(id, cwd string)
}

func (c *cwdCapturingRunner) NewSession(req app.NewSessionRequest) (string, error) {
	id, err := c.fakeAgentRunner.NewSession(req)
	if err == nil && c.onNew != nil {
		c.onNew(id, req.Cwd)
	}
	return id, err
}

func TestEngineSmartRunTitleAndRenameRun(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "workflow-runs.json")
	st, err := OpenRunStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
		return "failed", agent.StatusFailed
	})
	eng := NewEngine(EngineOptions{Agents: agents, Store: st})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "tpl-title",
		Name: "Dev Loop",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "In"},
			{ID: "w", Kind: config.NodeAgent, Title: "Work", Provider: "codex"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "w"}},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	r1, err := eng.Start(ctx, RunRequest{
		Graph: graph,
		Task:  "https://chowbus.atlassian.net/browse/POS-60536 修复小费失败",
		Cwd:   "/repo",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r1.Title, "POS-60536") || strings.Contains(r1.Title, "https://") {
		t.Fatalf("expected smart ticket title without raw URL, got %q", r1.Title)
	}
	if _, err := eng.Wait(ctx, r1.ID); err != nil {
		t.Fatal(err)
	}

	renamed, err := eng.RenameRun(r1.ID, "小费失败排查")
	if err != nil {
		t.Fatalf("RenameRun: %v", err)
	}
	if renamed.Title != "小费失败排查" || renamed.DisplayTitle() != "小费失败排查" {
		t.Fatalf("renamed title = %q", renamed.Title)
	}

	// Verify rename persisted to disk.
	reloaded, err := OpenRunStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	persisted, ok := reloaded.Get(r1.ID)
	if !ok || persisted.Title != "小费失败排查" {
		t.Fatalf("persisted title = %q (ok=%v)", persisted.Title, ok)
	}

	// RetryFromFailed preserves the custom run title.
	r2, err := eng.RetryFromFailed(ctx, r1.ID, "", nil)
	if err != nil {
		t.Fatalf("RetryFromFailed: %v", err)
	}
	if r2.Title != "小费失败排查" {
		t.Fatalf("retried run title = %q, want 小费失败排查", r2.Title)
	}
	_, _ = eng.Wait(ctx, r2.ID)
}

func TestEngineRunChangesAndMergeRunToMainCheckout(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	repoDir := initTestGitRepo(t, map[string]string{"main.go": "package main\n"})
	wtRoot := filepath.Join(t.TempDir(), "worktrees")
	wts := &gitx.Worktrees{Git: gitx.Git{Path: gitPath}, Root: wtRoot}
	st, err := OpenRunStore(filepath.Join(t.TempDir(), "workflow-runs.json"))
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	sessionCwds := map[string]string{}
	agents := newFakeAgentRunner(func(sid, _ string) (string, agent.Status) {
		mu.Lock()
		cwd := sessionCwds[sid]
		mu.Unlock()
		if err := os.WriteFile(filepath.Join(cwd, "feature.go"), []byte("package main\nfunc Feature() {}\n"), 0o600); err != nil {
			return err.Error(), agent.StatusFailed
		}
		return "added feature.go", agent.StatusDone
	})
	runner := &cwdCapturingRunner{fakeAgentRunner: agents, onNew: func(id, cwd string) {
		mu.Lock()
		sessionCwds[id] = cwd
		mu.Unlock()
	}}

	eng := NewEngine(EngineOptions{Agents: runner, Worktrees: wts, Store: st})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:       "wt-deliver",
		Name:     "Deliver Flow",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "impl"}},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	started, err := eng.Start(ctx, RunRequest{Graph: graph, Title: "Add Feature", Task: "implement feature", Cwd: repoDir, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil || final.Status != RunDone {
		t.Fatalf("final = %s err=%v", final.Status, err)
	}

	// RunChanges inspects the run worktree diff against its base commit.
	ch, err := eng.RunChanges(ctx, final.ID)
	if err != nil {
		t.Fatalf("RunChanges: %v", err)
	}
	if len(ch.Files) != 1 || ch.Files[0].Path != "feature.go" || !strings.Contains(ch.Patch, "func Feature()") {
		t.Fatalf("unexpected RunChanges: files=%+v patch=%q", ch.Files, ch.Patch)
	}

	// MergeRun applies the run worktree changes cleanly into main repoDir.
	nFiles, err := eng.MergeRun(ctx, final.ID)
	if err != nil {
		t.Fatalf("MergeRun: %v", err)
	}
	if nFiles != 1 {
		t.Fatalf("MergeRun nFiles = %d, want 1", nFiles)
	}
	got, err := os.ReadFile(filepath.Join(repoDir, "feature.go"))
	if err != nil || !strings.Contains(string(got), "func Feature()") {
		t.Fatalf("merged feature.go = %q err=%v", string(got), err)
	}
	updated, ok := eng.Get(final.ID)
	if !ok || !updated.WorktreeMerged || updated.WorktreeMergeFiles != 1 {
		t.Fatalf("expected WorktreeMerged=true files=1, got %+v", updated)
	}
	_ = eng.DeleteRun(final.ID)
}

func TestEngineRerunFromCompletedStageSameRunIDAndGuidance(t *testing.T) {
	st, err := OpenRunStore(filepath.Join(t.TempDir(), "workflow-runs.json"))
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	calls := map[string]int{}
	var s2Prompts []string
	agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(prompt, "S1"):
			calls["s1"]++
			return "s1-plan-v1", agent.StatusDone
		case strings.HasPrefix(prompt, "S2"):
			calls["s2"]++
			s2Prompts = append(s2Prompts, prompt)
			return fmt.Sprintf("s2-impl-v%d", calls["s2"]), agent.StatusDone
		default:
			calls["s3"]++
			return fmt.Sprintf("s3-review-v%d: %s", calls["s3"], prompt), agent.StatusDone
		}
	})

	eng := NewEngine(EngineOptions{Agents: agents, Store: st})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "tpl-stage-rerun",
		Name: "Stage Rerun Flow",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "s1", Kind: config.NodeAgent, Title: "Plan", Provider: "codex", Prompt: "S1 {{task}}"},
			{ID: "s2", Kind: config.NodeAgent, Title: "Implement", Provider: "codex", Prompt: "S2 {{upstream}}"},
			{ID: "gate", Kind: config.NodeGate, Title: "Approve"},
			{ID: "s3", Kind: config.NodeAgent, Title: "Review", Provider: "codex", Prompt: "S3 {{upstream}}"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "s1"},
			{ID: "e2", From: "s1", To: "s2"},
			{ID: "e3", From: "s2", To: "gate"},
			{ID: "e4", From: "gate", To: "s3"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Complete the entire workflow first (with AutoApproveGates for run 1).
	r1, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "build feature", Cwd: "/repo", AutoApproveGates: true})
	if err != nil {
		t.Fatal(err)
	}
	f1, err := eng.Wait(ctx, r1.ID)
	if err != nil || f1.Status != RunDone {
		t.Fatalf("run 1 = (%s, %v)", f1.Status, err)
	}

	// Preview rerun from completed middle stage s2: in & s1 preserved; s2, gate, s3 reset.
	plan, err := PlanRerun(f1, "s2")
	if err != nil {
		t.Fatalf("PlanRerun(s2): %v", err)
	}
	if !plan.PreservedIDs["in"] || !plan.PreservedIDs["s1"] || plan.PreservedIDs["s2"] {
		t.Fatalf("unexpected preserved set: %+v", plan.PreservedIDs)
	}
	if !plan.ResetIDs["s2"] || !plan.ResetIDs["gate"] || !plan.ResetIDs["s3"] || plan.ResetIDs["s1"] {
		t.Fatalf("unexpected reset set: %+v", plan.ResetIDs)
	}
	if len(plan.PrereqIDs) != 0 || plan.InterruptActive {
		t.Fatalf("expected no prereqs & inactive run, got prereq=%+v active=%v", plan.PrereqIDs, plan.InterruptActive)
	}

	// Rerun in-place from s2 with extra guidance; gate should pause for approval.
	r2, err := eng.RerunFromNode(ctx, RerunRequest{
		RunID:      r1.ID,
		FromNodeID: "s2",
		Note:       "focus on concurrency safety",
	})
	if err != nil {
		t.Fatalf("RerunFromNode: %v", err)
	}
	if r2.ID != r1.ID {
		t.Fatalf("rerun changed run ID: got %q want %q", r2.ID, r1.ID)
	}

	// Wait until gate pauses.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := eng.Get(r1.ID)
		if cur.Status == RunWaitingGate && cur.Nodes["gate"].Status == NodeWaitingGate {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	waiting, _ := eng.Get(r1.ID)
	if waiting.Status != RunWaitingGate || waiting.Nodes["gate"].Status != NodeWaitingGate {
		t.Fatalf("expected RunWaitingGate at gate, got status=%s nodes=%+v", waiting.Status, formatNodes(waiting.Nodes))
	}

	// Approve gate -> s3 runs with s2-impl-v2.
	if err := eng.ApproveGate(r1.ID, "gate", "ship v2"); err != nil {
		t.Fatalf("ApproveGate: %v", err)
	}
	f2, err := eng.Wait(ctx, r1.ID)
	if err != nil || f2.Status != RunDone {
		t.Fatalf("rerun final = (%s, %v)", f2.Status, err)
	}
	if len(eng.List(10)) != 1 {
		t.Fatalf("expected 1 run in history after in-place stage rerun, got %d", len(eng.List(10)))
	}
	mu.Lock()
	c1, c2, c3 := calls["s1"], calls["s2"], calls["s3"]
	p2 := append([]string(nil), s2Prompts...)
	mu.Unlock()
	if c1 != 1 || c2 != 2 || c3 != 2 {
		t.Fatalf("call counts = (s1:%d, s2:%d, s3:%d), want (1, 2, 2)", c1, c2, c3)
	}
	if len(p2) != 2 || !strings.Contains(p2[1], "s1-plan-v1") || !strings.Contains(p2[1], "focus on concurrency safety") {
		t.Fatalf("s2 rerun prompt missing preserved upstream or guidance: %q", p2)
	}
	if f2.Nodes["s2"].Attempts != 2 || f2.Nodes["s3"].Attempts != 2 || f2.Nodes["s1"].Attempts != 1 {
		t.Fatalf("unexpected attempts: s1=%d s2=%d s3=%d", f2.Nodes["s1"].Attempts, f2.Nodes["s2"].Attempts, f2.Nodes["s3"].Attempts)
	}
	if !strings.Contains(f2.Nodes["s3"].Output, "s2-impl-v2") || !strings.Contains(f2.Nodes["s3"].Output, "ship v2") {
		t.Fatalf("s3 did not receive rerun v2 output + gate note: %q", f2.Nodes["s3"].Output)
	}
}

func TestEngineRerunFromActiveWaitingGateAndValidation(t *testing.T) {
	st, err := OpenRunStore(filepath.Join(t.TempDir(), "workflow-runs.json"))
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	s1Count := 0
	agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(prompt, "PLAN") {
			s1Count++
			return fmt.Sprintf("proposal-v%d", s1Count), agent.StatusDone
		}
		return "executed: " + prompt, agent.StatusDone
	})

	eng := NewEngine(EngineOptions{Agents: agents, Store: st})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "tpl-gate-rewind",
		Name: "Gate Rewind Flow",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Topic"},
			{ID: "plan", Kind: config.NodeAgent, Title: "Propose", Provider: "codex", Prompt: "PLAN {{task}}"},
			{ID: "gate", Kind: config.NodeGate, Title: "Human Gate"},
			{ID: "exec", Kind: config.NodeAgent, Title: "Execute", Provider: "codex", Prompt: "EXEC {{upstream}}"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "plan"},
			{ID: "e2", From: "plan", To: "gate"},
			{ID: "e3", From: "gate", To: "exec"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	r1, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "design cache", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := eng.Get(r1.ID)
		if cur.Status == RunWaitingGate {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	waiting, _ := eng.Get(r1.ID)
	if waiting.Status != RunWaitingGate {
		t.Fatalf("expected RunWaitingGate, got %s", waiting.Status)
	}

	// Empty fromNodeID on active run is still rejected.
	if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID}); err == nil {
		t.Fatal("expected empty fromNodeID on active run to fail")
	}
	// Unknown node ID is rejected before stopping the active run.
	if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "no-such-node"}); err == nil || !strings.Contains(err.Error(), "unknown node") {
		t.Fatalf("expected unknown node error, got %v", err)
	}
	stillWaiting, _ := eng.Get(r1.ID)
	if stillWaiting.Status != RunWaitingGate {
		t.Fatalf("validation failure should not stop active run; status=%s", stillWaiting.Status)
	}

	// Rewind directly from active RunWaitingGate back to "plan" in the SAME run.
	plan, err := PlanRerun(stillWaiting, "plan")
	if err != nil || !plan.InterruptActive || !plan.PreservedIDs["in"] || !plan.ResetIDs["plan"] || !plan.ResetIDs["gate"] || !plan.ResetIDs["exec"] {
		t.Fatalf("unexpected active rewind plan: %+v err=%v", plan, err)
	}
	r2, err := eng.RerunFromNode(ctx, RerunRequest{
		RunID:            r1.ID,
		FromNodeID:       "plan",
		Note:             "add TTL eviction",
		AutoApproveGates: true,
	})
	if err != nil {
		t.Fatalf("RerunFromNode from waiting gate: %v", err)
	}
	if r2.ID != r1.ID {
		t.Fatalf("run ID changed: %q != %q", r2.ID, r1.ID)
	}
	final, err := eng.Wait(ctx, r1.ID)
	if err != nil || final.Status != RunDone {
		t.Fatalf("final after rewind = (%s, %v)", final.Status, err)
	}
	if !strings.Contains(final.Nodes["exec"].Output, "proposal-v2") {
		t.Fatalf("expected exec to use proposal-v2, got %q", final.Nodes["exec"].Output)
	}
}

func TestEngineRerunFromStagePrerequisitesAndLoopRecovery(t *testing.T) {
	// 1. Pulling incomplete upstream prerequisites when choosing a skipped downstream stage.
	st, err := OpenRunStore(filepath.Join(t.TempDir(), "workflow-runs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	failB := true
	calls := map[string]int{}
	agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(prompt, "A"):
			calls["A"]++
			return "out-A", agent.StatusDone
		case strings.HasPrefix(prompt, "B"):
			calls["B"]++
			if failB {
				return "err-B", agent.StatusFailed
			}
			return "out-B-ok", agent.StatusDone
		default:
			calls["C"]++
			return "out-C:" + prompt, agent.StatusDone
		}
	})
	eng := NewEngine(EngineOptions{Agents: agents, Store: st})
	defer eng.Close()

	chain := config.WorkflowGraph{
		ID:   "chain-prereq",
		Name: "Chain Prereq",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "A", Kind: config.NodeAgent, Title: "Step A", Provider: "codex", Prompt: "A {{task}}"},
			{ID: "B", Kind: config.NodeAgent, Title: "Step B", Provider: "codex", Prompt: "B {{upstream}}"},
			{ID: "C", Kind: config.NodeAgent, Title: "Step C", Provider: "codex", Prompt: "C {{upstream}}"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "A"},
			{ID: "e2", From: "A", To: "B"},
			{ID: "e3", From: "B", To: "C"},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	r1, err := eng.Start(ctx, RunRequest{Graph: chain, Task: "go", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	f1, err := eng.Wait(ctx, r1.ID)
	if err != nil || f1.Status != RunFailed || f1.Nodes["B"].Status != NodeFailed || f1.Nodes["C"].Status != NodeSkipped {
		t.Fatalf("unexpected run 1: status=%s nodes=%+v", f1.Status, formatNodes(f1.Nodes))
	}

	plan, err := PlanRerun(f1, "C")
	if err != nil {
		t.Fatalf("PlanRerun(C): %v", err)
	}
	if !plan.PreservedIDs["A"] || !plan.PrereqIDs["B"] || !plan.ResetIDs["B"] || !plan.ResetIDs["C"] || plan.ResetIDs["A"] {
		t.Fatalf("unexpected prereq plan for C: %+v", plan)
	}
	mu.Lock()
	failB = false
	mu.Unlock()
	if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "C"}); err != nil {
		t.Fatalf("RerunFromNode(C): %v", err)
	}
	f2, err := eng.Wait(ctx, r1.ID)
	if err != nil || f2.Status != RunDone {
		t.Fatalf("final after prereq rerun = (%s, %v)", f2.Status, err)
	}
	mu.Lock()
	cA, cB, cC := calls["A"], calls["B"], calls["C"]
	mu.Unlock()
	if cA != 1 || cB != 2 || cC != 1 {
		t.Fatalf("call counts = (A:%d, B:%d, C:%d), want (1, 2, 1)", cA, cB, cC)
	}

	// 2. Loop DAG (dev-loop) with review placed BEFORE fix in Nodes slice:
	//    test fails -> fix fails -> rerun directly from fix -> loop re-runs test (passes) -> review runs!
	var lmu sync.Mutex
	testPass := false
	fixPass := false
	loopCalls := map[string]int{}
	loopAgents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
		lmu.Lock()
		defer lmu.Unlock()
		switch {
		case strings.HasPrefix(prompt, "IMPL"):
			loopCalls["impl"]++
			return "impl-done", agent.StatusDone
		case strings.HasPrefix(prompt, "FIX"):
			loopCalls["fix"]++
			if !fixPass {
				return "fix-transient-err", agent.StatusFailed
			}
			testPass = true
			return "fix-applied", agent.StatusDone
		default:
			loopCalls["review"]++
			return fmt.Sprintf("review-v%d", loopCalls["review"]), agent.StatusDone
		}
	})
	shell := func(_ context.Context, _, _ string, _ []string, onLine func(string)) int {
		lmu.Lock()
		defer lmu.Unlock()
		loopCalls["test"]++
		if !testPass {
			onLine("FAIL TestBroken")
			return 1
		}
		onLine("PASS ok")
		return 0
	}
	loopEng := NewEngine(EngineOptions{Agents: loopAgents, Shell: shell})
	defer loopEng.Close()

	// Intentionally put "review" BEFORE "fix" to verify advanceLocked is order-independent.
	devLoop := config.WorkflowGraph{
		ID:   "dev-loop-test",
		Name: "Dev Loop",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "impl", Kind: config.NodeAgent, Title: "Impl", Provider: "codex", Prompt: "IMPL {{task}}"},
			{ID: "test", Kind: config.NodeShell, Title: "Test", Command: "go test ./..."},
			{ID: "review", Kind: config.NodeAgent, Title: "Review", Provider: "codex", Prompt: "REVIEW {{upstream}}"},
			{ID: "fix", Kind: config.NodeAgent, Title: "Fix", Provider: "codex", Prompt: "FIX {{upstream}}"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "l1", From: "in", To: "impl"},
			{ID: "l2", From: "impl", To: "test"},
			{ID: "l3", From: "test", To: "fix", Condition: config.EdgeOnFailure},
			{ID: "l4", From: "fix", To: "test", Loop: true, MaxIterations: 3},
			{ID: "l5", From: "test", To: "review", Condition: config.EdgeOnSuccess},
		},
	}

	lr1, err := loopEng.Start(ctx, RunRequest{Graph: devLoop, Task: "fix race", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	lf1, err := loopEng.Wait(ctx, lr1.ID)
	if err != nil || lf1.Status != RunFailed || lf1.Nodes["test"].Status != NodeFailed || lf1.Nodes["fix"].Status != NodeFailed || lf1.Nodes["review"].Status != NodeSkipped {
		t.Fatalf("unexpected dev-loop run 1: status=%s nodes=%+v", lf1.Status, formatNodes(lf1.Nodes))
	}

	// PlanRerun(fix): test stays Failed (satisfying on_failure), fix & review reset, impl preserved!
	lp, err := PlanRerun(lf1, "fix")
	if err != nil {
		t.Fatalf("PlanRerun(fix): %v", err)
	}
	if !lp.ResetIDs["fix"] || !lp.ResetIDs["review"] || lp.ResetIDs["test"] || len(lp.PrereqIDs) != 0 {
		t.Fatalf("unexpected dev-loop plan for fix: %+v", lp)
	}

	lmu.Lock()
	fixPass = true
	lmu.Unlock()
	if _, err := loopEng.RerunFromNode(ctx, RerunRequest{RunID: lr1.ID, FromNodeID: "fix"}); err != nil {
		t.Fatalf("RerunFromNode(fix): %v", err)
	}
	lf2, err := loopEng.Wait(ctx, lr1.ID)
	if err != nil || lf2.Status != RunDone || lf2.Nodes["review"].Status != NodeDone {
		t.Fatalf("dev-loop rerun from fix = (%s, %v) nodes=%+v", lf2.Status, err, formatNodes(lf2.Nodes))
	}
	lmu.Lock()
	cImpl, cTest, cFix, cRev := loopCalls["impl"], loopCalls["test"], loopCalls["fix"], loopCalls["review"]
	lmu.Unlock()
	if cImpl != 1 || cTest != 2 || cFix != 2 || cRev != 1 {
		t.Fatalf("loop calls = (impl:%d, test:%d, fix:%d, review:%d), want (1, 2, 2, 1)", cImpl, cTest, cFix, cRev)
	}

	// Now rerun ONLY "review" after RunDone: impl, test stay untouched; only review runs again.
	if _, err := loopEng.RerunFromNode(ctx, RerunRequest{RunID: lr1.ID, FromNodeID: "review"}); err != nil {
		t.Fatalf("RerunFromNode(review): %v", err)
	}
	lf3, err := loopEng.Wait(ctx, lr1.ID)
	if err != nil || lf3.Status != RunDone {
		t.Fatalf("dev-loop rerun from review = (%s, %v)", lf3.Status, err)
	}
	lmu.Lock()
	cImpl, cTest, cFix, cRev = loopCalls["impl"], loopCalls["test"], loopCalls["fix"], loopCalls["review"]
	lmu.Unlock()
	if cImpl != 1 || cTest != 2 || cFix != 2 || cRev != 2 {
		t.Fatalf("after review-only rerun calls = (impl:%d, test:%d, fix:%d, review:%d), want (1, 2, 2, 2)", cImpl, cTest, cFix, cRev)
	}
}

func TestEngineRerunCleansReplacedPerNodeWorktree(t *testing.T) {
	repoDir := t.TempDir()
	wts := &trackingWorktrees{}
	agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
		return "done", agent.StatusDone
	})
	eng := NewEngine(EngineOptions{Agents: agents, Worktrees: wts})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "node-wt-rerun",
		Name: "Node WT Rerun",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "work", Kind: config.NodeAgent, Title: "Work", Provider: "codex", Worktree: true},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "work"}},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	r1, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "task", Cwd: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	f1, err := eng.Wait(ctx, r1.ID)
	if err != nil || f1.Status != RunDone {
		t.Fatalf("run 1 = (%s, %v)", f1.Status, err)
	}
	firstWT := f1.Nodes["work"].WorktreePath
	if firstWT == "" {
		t.Fatal("expected per-node worktree path on run 1")
	}

	if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "work"}); err != nil {
		t.Fatalf("RerunFromNode(work): %v", err)
	}
	f2, err := eng.Wait(ctx, r1.ID)
	if err != nil || f2.Status != RunDone {
		t.Fatalf("run 2 = (%s, %v)", f2.Status, err)
	}
	if f2.Nodes["work"].WorktreePath == "" || f2.Nodes["work"].WorktreePath == firstWT {
		t.Fatalf("expected fresh node worktree on rerun, got %q (first=%q)", f2.Nodes["work"].WorktreePath, firstWT)
	}

	// Async cleanup removes the replaced per-node worktree.
	deadline := time.Now().Add(2 * time.Second)
	cleaned := false
	for time.Now().Before(deadline) {
		for _, p := range wts.removedList() {
			if p.Path == firstWT {
				cleaned = true
				break
			}
		}
		if cleaned {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !cleaned {
		t.Fatalf("expected replaced node worktree %q to be cleaned up, removed=%+v", firstWT, wts.removedList())
	}
}

type blockingMergeWorktrees struct {
	trackingWorktrees
	blockMergeOnce sync.Once
	mergeStarted   chan struct{}
	mergeExited    chan struct{}
	mergeCanceled  chan struct{}
	createStarted  chan struct{}
	createRelease  chan struct{}
}

func (b *blockingMergeWorktrees) Create(ctx context.Context, dir, title string) (gitx.Worktree, error) {
	if b.createStarted != nil {
		select {
		case b.createStarted <- struct{}{}:
		default:
		}
		<-b.createRelease
	}
	return b.trackingWorktrees.Create(ctx, dir, title)
}

func (b *blockingMergeWorktrees) Merge(ctx context.Context, _ gitx.Worktree, _ string) (int, error) {
	blocked := false
	if b.mergeStarted != nil {
		b.blockMergeOnce.Do(func() {
			blocked = true
			select {
			case b.mergeStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			if b.mergeCanceled != nil {
				close(b.mergeCanceled)
			}
			if b.mergeExited != nil {
				close(b.mergeExited)
			}
		})
	}
	if blocked {
		return 0, ctx.Err()
	}
	return 0, gitx.ErrNothingToMerge
}

func TestEngineRerunReviewRegressions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	// Regression #1: forceReadyNode must NOT bypass a reset prerequisite that fails again.
	t.Run("PrereqFailsAgainDoesNotForceTarget", func(t *testing.T) {
		var mu sync.Mutex
		calls := map[string]int{}
		agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.HasPrefix(prompt, "A"):
				calls["A"]++
				return "out-A", agent.StatusDone
			case strings.HasPrefix(prompt, "B"):
				calls["B"]++
				return "still-broken", agent.StatusFailed
			default:
				calls["C"]++
				return "should-not-run", agent.StatusDone
			}
		})
		eng := NewEngine(EngineOptions{Agents: agents})
		defer eng.Close()

		chain := config.WorkflowGraph{
			ID: "r1", Name: "Prereq Fails Again",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "A", Kind: config.NodeAgent, Title: "A", Provider: "codex", Prompt: "A"},
				{ID: "B", Kind: config.NodeAgent, Title: "B", Provider: "codex", Prompt: "B"},
				{ID: "C", Kind: config.NodeAgent, Title: "C", Provider: "codex", Prompt: "C"},
			},
			Edges: []config.WorkflowEdge{
				{ID: "e1", From: "in", To: "A"},
				{ID: "e2", From: "A", To: "B"},
				{ID: "e3", From: "B", To: "C"},
			},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: chain, Task: "go", Cwd: "/repo"})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = eng.Wait(ctx, r1.ID)

		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "C"}); err != nil {
			t.Fatalf("RerunFromNode(C): %v", err)
		}
		f2, err := eng.Wait(ctx, r1.ID)
		if err != nil || f2.Status != RunFailed || f2.Nodes["B"].Status != NodeFailed || f2.Nodes["C"].Status != NodeSkipped {
			t.Fatalf("expected B=failed C=skipped, got status=%s nodes=%+v", f2.Status, formatNodes(f2.Nodes))
		}
		mu.Lock()
		cC := calls["C"]
		mu.Unlock()
		if cC != 0 {
			t.Fatalf("target C must NOT run when prerequisite B failed again; C calls=%d", cC)
		}
	})

	// Regression #2 & #5: Completed dev-loop rerunning from "fix" waits for loop->test
	// before running "review", and empty FromNodeID on RunDone returns an error.
	t.Run("CompletedLoopRerunFromFixOrdersTestBeforeReviewAndRejectsEmptyFromNode", func(t *testing.T) {
		var mu sync.Mutex
		var order []string
		testRun := 0
		agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.HasPrefix(prompt, "IMPL"):
				order = append(order, "impl")
				return "impl-v1", agent.StatusDone
			case strings.HasPrefix(prompt, "FIX"):
				order = append(order, "fix")
				return "fix-v2", agent.StatusDone
			default:
				order = append(order, "review")
				return "review-of:" + prompt, agent.StatusDone
			}
		})
		shell := func(_ context.Context, _, _ string, _ []string, onLine func(string)) int {
			mu.Lock()
			testRun++
			n := testRun
			order = append(order, fmt.Sprintf("test-%d", n))
			mu.Unlock()
			onLine(fmt.Sprintf("PASS run-%d", n))
			return 0
		}
		eng := NewEngine(EngineOptions{Agents: agents, Shell: shell})
		defer eng.Close()

		devLoop := config.WorkflowGraph{
			ID: "r2", Name: "Dev Loop",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "impl", Kind: config.NodeAgent, Title: "Impl", Provider: "codex", Prompt: "IMPL"},
				{ID: "test", Kind: config.NodeShell, Title: "Test", Command: "go test ./..."},
				{ID: "fix", Kind: config.NodeAgent, Title: "Fix", Provider: "codex", Prompt: "FIX"},
				{ID: "review", Kind: config.NodeAgent, Title: "Review", Provider: "codex", Prompt: "REVIEW {{upstream}}"},
			},
			Edges: []config.WorkflowEdge{
				{ID: "l1", From: "in", To: "impl"},
				{ID: "l2", From: "impl", To: "test"},
				{ID: "l3", From: "test", To: "fix", Condition: config.EdgeOnFailure},
				{ID: "l4", From: "fix", To: "test", Loop: true, MaxIterations: 3},
				{ID: "l5", From: "test", To: "review", Condition: config.EdgeOnSuccess},
			},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: devLoop, Task: "ship", Cwd: "/repo"})
		if err != nil {
			t.Fatal(err)
		}
		f1, err := eng.Wait(ctx, r1.ID)
		if err != nil || f1.Status != RunDone || f1.Nodes["fix"].Status != NodeSkipped {
			t.Fatalf("run 1 = (%s, %v) nodes=%+v", f1.Status, err, formatNodes(f1.Nodes))
		}

		// Regression #5: empty fromNodeID on already RunDone conditional workflow must error.
		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID}); err == nil {
			t.Fatal("expected error when retrying completed conditional workflow with empty fromNodeID")
		}

		// Regression #2: rerun from "fix" on RunDone graph.
		plan, err := PlanRerun(f1, "fix")
		if err != nil {
			t.Fatalf("PlanRerun(fix): %v", err)
		}
		if !plan.LoopPendingIDs["test"] || !plan.LoopExitIDs["review"] || plan.PreservedIDs["test"] {
			t.Fatalf("unexpected loop plan: %+v", plan)
		}
		mu.Lock()
		order = nil
		mu.Unlock()

		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "fix"}); err != nil {
			t.Fatalf("RerunFromNode(fix): %v", err)
		}
		f2, err := eng.Wait(ctx, r1.ID)
		if err != nil || f2.Status != RunDone {
			t.Fatalf("run 2 = (%s, %v)", f2.Status, err)
		}
		mu.Lock()
		gotOrder := append([]string(nil), order...)
		mu.Unlock()
		wantOrder := []string{"fix", "test-2", "review"}
		if strings.Join(gotOrder, ",") != strings.Join(wantOrder, ",") {
			t.Fatalf("execution order = %v, want %v (review must wait for loop test-2)", gotOrder, wantOrder)
		}
		if !strings.Contains(f2.Nodes["review"].Output, "PASS run-2") {
			t.Fatalf("review received stale test output: %q", f2.Nodes["review"].Output)
		}
	})

	// Regression #3: Active sibling branch is explicitly included in PlanRerun ResetIDs & InterruptedIDs.
	t.Run("ActiveParallelSiblingIncludedInPlanRerun", func(t *testing.T) {
		rec := RunRecord{
			ID: "run-par", Status: RunRunning, Cwd: "/repo",
			Graph: config.WorkflowGraph{
				Nodes: []config.WorkflowNode{
					{ID: "in", Kind: config.NodeInput, Title: "Task"},
					{ID: "docs", Kind: config.NodeAgent, Title: "Docs"},
					{ID: "publish", Kind: config.NodeAgent, Title: "Publish"},
					{ID: "tests", Kind: config.NodeAgent, Title: "Tests"},
				},
				Edges: []config.WorkflowEdge{
					{ID: "e1", From: "in", To: "docs"},
					{ID: "e2", From: "docs", To: "publish"},
					{ID: "e3", From: "in", To: "tests"},
				},
			},
			Nodes: map[string]*NodeState{
				"in":      {NodeID: "in", Status: NodeDone},
				"docs":    {NodeID: "docs", Status: NodeRunning},
				"publish": {NodeID: "publish", Status: NodeIdle},
				"tests":   {NodeID: "tests", Status: NodeDone},
			},
		}
		plan, err := PlanRerun(rec, "tests")
		if err != nil {
			t.Fatalf("PlanRerun(tests): %v", err)
		}
		if !plan.ResetIDs["tests"] || !plan.ResetIDs["docs"] || !plan.ResetIDs["publish"] {
			t.Fatalf("expected active sibling branch in ResetIDs, got %+v", plan.ResetIDs)
		}
		if !plan.InterruptedIDs["docs"] || !plan.InterruptedIDs["publish"] || plan.InterruptedIDs["tests"] {
			t.Fatalf("unexpected InterruptedIDs: %+v", plan.InterruptedIDs)
		}
		if !plan.PreservedIDs["in"] {
			t.Fatalf("expected in preserved, got %+v", plan.PreservedIDs)
		}
	})

	// Regression #4a: RerunFromNode cancels & waits for in-flight finishNodeWithMerge before restarting.
	t.Run("RerunWaitsForInFlightNodeWorktreeMerge", func(t *testing.T) {
		repoDir := t.TempDir()
		mergeStarted := make(chan struct{}, 1)
		mergeExited := make(chan struct{})
		mergeCanceled := make(chan struct{})
		wts := &blockingMergeWorktrees{
			mergeStarted:  mergeStarted,
			mergeExited:   mergeExited,
			mergeCanceled: mergeCanceled,
		}
		var mu sync.Mutex
		calls := 0
		agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			return fmt.Sprintf("out-%d", n), agent.StatusDone
		})
		eng := NewEngine(EngineOptions{Agents: agents, Worktrees: wts})
		defer eng.Close()

		graph := config.WorkflowGraph{
			ID: "r4a", Name: "Merge Race", Worktree: true,
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "work", Kind: config.NodeAgent, Title: "Work", Provider: "codex", Worktree: true},
			},
			Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "work"}},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "t", Cwd: repoDir, Worktree: true})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-mergeStarted:
		case <-ctx.Done():
			t.Fatal("timed out waiting for node worktree merge to start")
		}
		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "work"}); err != nil {
			t.Fatalf("RerunFromNode during merge: %v", err)
		}
		select {
		case <-mergeExited:
		default:
			t.Fatal("RerunFromNode returned before in-flight merge exited")
		}
		select {
		case <-mergeCanceled:
		default:
			t.Fatal("expected in-flight merge context to be canceled by RerunFromNode")
		}
		final, err := eng.Wait(ctx, r1.ID)
		if err != nil || final.Status != RunDone {
			t.Fatalf("final after merge-race rerun = (%s, %v)", final.Status, err)
		}
	})

	// Regression #4b: DeleteRun during RerunFromNode cancels rerun instead of resurrecting deleted run.
	t.Run("DeleteRunDuringRerunDoesNotResurrect", func(t *testing.T) {
		repoDir := t.TempDir()
		st, err := OpenRunStore(filepath.Join(t.TempDir(), "runs.json"))
		if err != nil {
			t.Fatal(err)
		}
		createStarted := make(chan struct{}, 1)
		createRelease := make(chan struct{})
		wts := &blockingMergeWorktrees{
			createStarted: createStarted,
			createRelease: createRelease,
		}
		eng := NewEngine(EngineOptions{Worktrees: wts, Store: st})
		defer eng.Close()

		// Save a finished run whose worktree directory no longer exists so RerunFromNode calls Create.
		rec := RunRecord{
			ID: "run-del-race", WorkflowID: "wf", WorkflowName: "Del Race", Task: "t", Cwd: repoDir,
			WorktreeDir: filepath.Join(repoDir, "missing-wt"), Status: RunDone,
			Graph: config.WorkflowGraph{
				Worktree: true,
				Nodes:    []config.WorkflowNode{{ID: "in", Kind: config.NodeInput, Title: "Task"}},
			},
			Nodes: map[string]*NodeState{"in": {NodeID: "in", Status: NodeDone}},
		}
		if err := st.Save(rec); err != nil {
			t.Fatal(err)
		}

		rerunErr := make(chan error, 1)
		go func() {
			_, err := eng.RerunFromNode(ctx, RerunRequest{RunID: rec.ID, FromNodeID: "in"})
			rerunErr <- err
		}()
		select {
		case <-createStarted:
		case <-ctx.Done():
			t.Fatal("timed out waiting for RerunFromNode worktree Create")
		}
		if err := eng.DeleteRun(rec.ID); err != nil {
			t.Fatalf("DeleteRun: %v", err)
		}
		close(createRelease)

		err = <-rerunErr
		if err == nil || !strings.Contains(err.Error(), "deleted") {
			t.Fatalf("expected deleted error from RerunFromNode, got %v", err)
		}
		if _, found := eng.Get(rec.ID); found {
			t.Fatal("deleted run was resurrected by concurrent RerunFromNode")
		}
	})

	// Regression #6 & #9: Wait follows in-place rerun across active replacement,
	// and Gate rerun with Note surfaces the note while pausing for human approval.
	t.Run("WaitFollowsInPlaceRerunAndGateSurfacesNote", func(t *testing.T) {
		var mu sync.Mutex
		n := 0
		agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
			mu.Lock()
			n++
			v := n
			mu.Unlock()
			return fmt.Sprintf("plan-v%d", v), agent.StatusDone
		})
		eng := NewEngine(EngineOptions{Agents: agents})
		defer eng.Close()

		graph := config.WorkflowGraph{
			ID: "r6", Name: "Wait & Gate Note",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "plan", Kind: config.NodeAgent, Title: "Plan", Provider: "codex", Prompt: "PLAN"},
				{ID: "gate", Kind: config.NodeGate, Title: "Gate"},
			},
			Edges: []config.WorkflowEdge{
				{ID: "e1", From: "in", To: "plan"},
				{ID: "e2", From: "plan", To: "gate"},
			},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "go", Cwd: "/repo"})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, _ := eng.Get(r1.ID)
			if cur.Status == RunWaitingGate {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}

		// Start concurrent Wait while run is paused at gate, then rerun in-place with AutoApproveGates.
		waitDone := make(chan RunRecord, 1)
		waitErr := make(chan error, 1)
		go func() {
			rec, err := eng.Wait(ctx, r1.ID)
			if err != nil {
				waitErr <- err
				return
			}
			waitDone <- rec
		}()
		time.Sleep(25 * time.Millisecond)

		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "plan", AutoApproveGates: true}); err != nil {
			t.Fatalf("RerunFromNode(plan): %v", err)
		}
		select {
		case err := <-waitErr:
			t.Fatalf("Wait error: %v", err)
		case final := <-waitDone:
			if final.Status != RunDone || final.Nodes["plan"].Output != "plan-v2" {
				t.Fatalf("Wait returned premature/wrong record: status=%s plan=%q", final.Status, final.Nodes["plan"].Output)
			}
		case <-ctx.Done():
			t.Fatal("Wait timed out after in-place rerun")
		}

		// Regression #9: Rerun from Gate with Note & AutoApproveGates=false surfaces note in Gate output.
		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "gate", Note: "double check rollback"}); err != nil {
			t.Fatalf("RerunFromNode(gate): %v", err)
		}
		waiting, _ := eng.Get(r1.ID)
		if waiting.Status != RunWaitingGate || waiting.Nodes["gate"].GateNote != "double check rollback" || !strings.Contains(waiting.Nodes["gate"].Output, "double check rollback") {
			t.Fatalf("expected waiting gate to surface rerun note, got status=%s gate=%+v", waiting.Status, waiting.Nodes["gate"])
		}
	})
}

func TestRerunFromNodeWithUpdatedTemplateGraph(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	t.Run("AddDownstreamStageOnCompletedRun", func(t *testing.T) {
		st, err := OpenRunStore(filepath.Join(t.TempDir(), "workflow-runs.json"))
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		calls := map[string]int{}
		agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.Contains(prompt, "PLAN_V1"):
				calls["plan"]++
				return "plan-output-v1", agent.StatusDone
			case strings.Contains(prompt, "REVIEW_V2"):
				calls["review"]++
				return "review-output-v2", agent.StatusDone
			default:
				return "ok", agent.StatusDone
			}
		})
		eng := NewEngine(EngineOptions{Agents: agents, Store: st})
		defer eng.Close()

		v1 := config.WorkflowGraph{
			ID: "wf-sync-1", Name: "Ship Flow v1",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "plan", Kind: config.NodeAgent, Title: "Plan", Provider: "codex", Prompt: "PLAN_V1 {{task}}"},
			},
			Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "plan"}},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: v1, Task: "ship feature", Cwd: "/repo"})
		if err != nil {
			t.Fatal(err)
		}
		done1, err := eng.Wait(ctx, r1.ID)
		if err != nil || done1.Status != RunDone {
			t.Fatalf("initial run = (%+v, %v), want RunDone", done1, err)
		}

		v2 := config.WorkflowGraph{
			ID: "wf-sync-1", Name: "Ship Flow v2",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "plan", Kind: config.NodeAgent, Title: "Plan", Provider: "codex", Prompt: "PLAN_V1 {{task}}"},
				{ID: "review", Kind: config.NodeAgent, Title: "Review", Provider: "codex", Prompt: "REVIEW_V2 {{upstream}}"},
			},
			Edges: []config.WorkflowEdge{
				{ID: "e1", From: "in", To: "plan"},
				{ID: "e2", From: "plan", To: "review"},
			},
		}

		plan, err := PlanRerunWithGraph(done1, "", &v2)
		if err != nil {
			t.Fatalf("PlanRerunWithGraph: %v", err)
		}
		if !plan.PreservedIDs["in"] || !plan.PreservedIDs["plan"] || !plan.AddedIDs["review"] || !plan.ResetIDs["review"] {
			t.Fatalf("unexpected plan: %+v", plan)
		}

		restarted, err := eng.RerunFromNode(ctx, RerunRequest{
			RunID: r1.ID,
			Graph: &v2,
		})
		if err != nil {
			t.Fatalf("RerunFromNode with updated graph: %v", err)
		}
		if restarted.ID != r1.ID {
			t.Fatalf("run ID changed: got %q want %q", restarted.ID, r1.ID)
		}
		done2, err := eng.Wait(ctx, r1.ID)
		if err != nil || done2.Status != RunDone {
			t.Fatalf("synced rerun = (%+v, %v), want RunDone", done2, err)
		}
		if done2.WorkflowName != "Ship Flow v2" || len(done2.Graph.Nodes) != 3 {
			t.Fatalf("expected updated graph persisted on run, got name=%q nodes=%d", done2.WorkflowName, len(done2.Graph.Nodes))
		}
		if done2.Nodes["plan"].Output != "plan-output-v1" || done2.Nodes["review"].Output != "review-output-v2" {
			t.Fatalf("unexpected outputs: plan=%+v review=%+v", done2.Nodes["plan"], done2.Nodes["review"])
		}
		mu.Lock()
		planCalls, reviewCalls := calls["plan"], calls["review"]
		mu.Unlock()
		if planCalls != 1 || reviewCalls != 1 {
			t.Fatalf("expected plan preserved (1 call) and review executed (1 call), got plan=%d review=%d", planCalls, reviewCalls)
		}
		persisted, ok := st.Get(r1.ID)
		if !ok || persisted.WorkflowName != "Ship Flow v2" || len(persisted.Graph.Nodes) != 3 {
			t.Fatalf("expected persisted run updated in RunStore, got %+v ok=%v", persisted, ok)
		}
	})

	t.Run("InsertUpstreamStageAndEditPrompt", func(t *testing.T) {
		var mu sync.Mutex
		var order []string
		agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.Contains(prompt, "IMPL_V1"):
				order = append(order, "impl-v1")
				return "impl-v1-out", agent.StatusDone
			case strings.Contains(prompt, "PLAN_V2"):
				order = append(order, "plan-v2")
				return "plan-v2-out", agent.StatusDone
			case strings.Contains(prompt, "IMPL_V2"):
				order = append(order, "impl-v2")
				return "impl-v2-out", agent.StatusDone
			default:
				return "ok", agent.StatusDone
			}
		})
		eng := NewEngine(EngineOptions{Agents: agents})
		defer eng.Close()

		v1 := config.WorkflowGraph{
			ID: "wf-sync-2", Name: "Build Flow",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex", Prompt: "IMPL_V1 {{task}}"},
			},
			Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "impl"}},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: v1, Task: "build", Cwd: "/repo"})
		if err != nil {
			t.Fatal(err)
		}
		done1, err := eng.Wait(ctx, r1.ID)
		if err != nil || done1.Status != RunDone {
			t.Fatalf("initial run = (%+v, %v)", done1, err)
		}

		v2 := config.WorkflowGraph{
			ID: "wf-sync-2", Name: "Build Flow",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "plan", Kind: config.NodeAgent, Title: "Plan", Provider: "codex", Prompt: "PLAN_V2 {{task}}"},
				{ID: "impl", Kind: config.NodeAgent, Title: "Implement", Provider: "codex", Prompt: "IMPL_V2 {{upstream}}"},
			},
			Edges: []config.WorkflowEdge{
				{ID: "e1", From: "in", To: "plan"},
				{ID: "e2", From: "plan", To: "impl"},
			},
		}
		plan, err := PlanRerunWithGraph(done1, "impl", &v2)
		if err != nil {
			t.Fatalf("PlanRerunWithGraph: %v", err)
		}
		if !plan.PreservedIDs["in"] || !plan.AddedIDs["plan"] || !plan.PrereqIDs["plan"] || !plan.ResetIDs["impl"] || plan.InterruptedIDs["plan"] {
			t.Fatalf("unexpected plan for inserted prereq: %+v", plan)
		}
		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "impl", Graph: &v2}); err != nil {
			t.Fatalf("RerunFromNode: %v", err)
		}
		done2, err := eng.Wait(ctx, r1.ID)
		if err != nil || done2.Status != RunDone {
			t.Fatalf("synced rerun = (%+v, %v)", done2, err)
		}
		mu.Lock()
		gotOrder := append([]string(nil), order...)
		mu.Unlock()
		wantOrder := []string{"impl-v1", "plan-v2", "impl-v2"}
		if strings.Join(gotOrder, ",") != strings.Join(wantOrder, ",") {
			t.Fatalf("execution order = %v, want %v", gotOrder, wantOrder)
		}
	})

	t.Run("RemoveNodeCleansUpOrphanWorktree", func(t *testing.T) {
		repoDir := t.TempDir()
		wt := &trackingWorktrees{}
		agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
			return "done", agent.StatusDone
		})
		eng := NewEngine(EngineOptions{Agents: agents, Worktrees: wt})
		defer eng.Close()

		v1 := config.WorkflowGraph{
			ID: "wf-sync-3", Name: "WT Flow",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "old-step", Kind: config.NodeAgent, Title: "Old Step", Provider: "codex", Worktree: true, Prompt: "OLD"},
			},
			Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "old-step"}},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: v1, Task: "wt task", Cwd: repoDir})
		if err != nil {
			t.Fatal(err)
		}
		done1, err := eng.Wait(ctx, r1.ID)
		if err != nil || done1.Status != RunDone {
			t.Fatalf("initial run = (%+v, %v)", done1, err)
		}
		oldWTPath := done1.Nodes["old-step"].WorktreePath
		if oldWTPath == "" {
			t.Fatalf("expected old-step to have a node worktree, got %+v", done1.Nodes["old-step"])
		}

		v2 := config.WorkflowGraph{
			ID: "wf-sync-3", Name: "WT Flow",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "new-step", Kind: config.NodeAgent, Title: "New Step", Provider: "codex", Prompt: "NEW"},
			},
			Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "new-step"}},
		}
		plan, err := PlanRerunWithGraph(done1, "new-step", &v2)
		if err != nil {
			t.Fatalf("PlanRerunWithGraph: %v", err)
		}
		if len(plan.RemovedTitles) != 1 || plan.RemovedTitles[0] != "Old Step" {
			t.Fatalf("RemovedTitles = %v, want [Old Step]", plan.RemovedTitles)
		}
		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "new-step", Graph: &v2}); err != nil {
			t.Fatalf("RerunFromNode: %v", err)
		}
		done2, err := eng.Wait(ctx, r1.ID)
		if err != nil || done2.Status != RunDone {
			t.Fatalf("rerun = (%+v, %v)", done2, err)
		}
		if _, still := done2.Nodes["old-step"]; still {
			t.Fatalf("removed node old-step should not remain in rec.Nodes: %+v", done2.Nodes)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, rem := range wt.removedList() {
				if rem.Path == oldWTPath {
					return
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("expected removed node worktree %q to be cleaned up, removed=%+v", oldWTPath, wt.removedList())
	})

	t.Run("InvalidOverrideGraphLeavesActiveRunIntact", func(t *testing.T) {
		eng := NewEngine(EngineOptions{})
		defer eng.Close()

		v1 := config.WorkflowGraph{
			ID: "wf-sync-4", Name: "Gate Flow",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "gate", Kind: config.NodeGate, Title: "Approve"},
			},
			Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "gate"}},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: v1, Task: "check", Cwd: "/repo"})
		if err != nil {
			t.Fatal(err)
		}
		if r1.Status != RunWaitingGate {
			t.Fatalf("status = %s, want waiting_gate", r1.Status)
		}
		badGraphs := []config.WorkflowGraph{
			{ID: "wf-sync-4", Name: "Empty"},
			{ID: "wf-sync-4", Name: "Dup", Nodes: []config.WorkflowNode{{ID: "a", Kind: config.NodeInput}, {ID: "a", Kind: config.NodeGate}}},
			{ID: "wf-sync-4", Name: "SpaceID", Nodes: []config.WorkflowNode{{ID: " a ", Kind: config.NodeInput}}},
			{ID: "wf-sync-4", Name: "Dangling", Nodes: []config.WorkflowNode{{ID: "a", Kind: config.NodeInput}}, Edges: []config.WorkflowEdge{{ID: "e1", From: "a", To: "missing"}}},
			{
				ID: "wf-sync-4", Name: "Cycle",
				Nodes: []config.WorkflowNode{{ID: "a", Kind: config.NodeGate}, {ID: "b", Kind: config.NodeGate}},
				Edges: []config.WorkflowEdge{{ID: "e1", From: "a", To: "b"}, {ID: "e2", From: "b", To: "a"}},
			},
		}
		tooMany := config.WorkflowGraph{ID: "wf-sync-4", Name: "TooMany"}
		for i := range config.MaxWorkflowNodes + 1 {
			tooMany.Nodes = append(tooMany.Nodes, config.WorkflowNode{ID: fmt.Sprintf("n-%d", i), Kind: config.NodeGate})
		}
		badGraphs = append(badGraphs, tooMany)
		for i, bad := range badGraphs {
			g := bad
			if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "a", Graph: &g}); err == nil {
				t.Fatalf("case %d: expected error for invalid override graph", i)
			}
		}
		shellOverride := config.WorkflowGraph{
			ID: "wf-sync-4", Name: "With Shell",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "sh", Kind: config.NodeShell, Title: "Run", Command: "echo hi"},
			},
			Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "sh"}},
		}
		if _, err := eng.RerunFromNode(ctx, RerunRequest{
			RunID:         r1.ID,
			FromNodeID:    "sh",
			Graph:         &shellOverride,
			DisallowShell: true,
		}); err == nil {
			t.Fatal("expected DisallowShell to reject override graph introducing a shell node")
		}
		cur, ok := eng.Get(r1.ID)
		if !ok || cur.Status != RunWaitingGate {
			t.Fatalf("active run should stay waiting_gate after rejected override, got status=%s ok=%v", cur.Status, ok)
		}
	})

	t.Run("EditExistingNodeOnCompletedRunWithEmptyFromNode", func(t *testing.T) {
		var mu sync.Mutex
		calls := map[string]int{}
		agents := newFakeAgentRunner(func(_, prompt string) (string, agent.Status) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.Contains(prompt, "IMPL"):
				calls["impl"]++
				return "impl-done", agent.StatusDone
			case strings.Contains(prompt, "FIX"):
				calls["fix"]++
				return "fix-done", agent.StatusDone
			case strings.Contains(prompt, "REVIEW_V1"):
				calls["review-v1"]++
				return "review-v1-out", agent.StatusDone
			case strings.Contains(prompt, "REVIEW_V2"):
				calls["review-v2"]++
				return "review-v2-out", agent.StatusDone
			default:
				return "ok", agent.StatusDone
			}
		})
		shell := func(_ context.Context, _, _ string, _ []string, _ func(string)) int {
			mu.Lock()
			calls["test"]++
			mu.Unlock()
			return 0
		}
		eng := NewEngine(EngineOptions{Agents: agents, Shell: shell})
		defer eng.Close()

		devV1 := config.WorkflowGraph{
			ID: "wf-sync-5", Name: "Dev Loop",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "impl", Kind: config.NodeAgent, Title: "Impl", Provider: "codex", Prompt: "IMPL"},
				{ID: "test", Kind: config.NodeShell, Title: "Test", Command: "go test ./..."},
				{ID: "fix", Kind: config.NodeAgent, Title: "Fix", Provider: "codex", Prompt: "FIX"},
				{ID: "review", Kind: config.NodeAgent, Title: "Review", Provider: "claude", Prompt: "REVIEW_V1"},
			},
			Edges: []config.WorkflowEdge{
				{ID: "e1", From: "in", To: "impl"},
				{ID: "e2", From: "impl", To: "test"},
				{ID: "e3", From: "test", To: "fix", Condition: config.EdgeOnFailure},
				{ID: "e4", From: "fix", To: "test", Loop: true, MaxIterations: 2},
				{ID: "e5", From: "test", To: "review", Condition: config.EdgeOnSuccess},
			},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: devV1, Task: "ship", Cwd: "/repo"})
		if err != nil {
			t.Fatal(err)
		}
		done1, err := eng.Wait(ctx, r1.ID)
		if err != nil || done1.Status != RunDone || done1.Nodes["fix"].Status != NodeSkipped {
			t.Fatalf("initial run = (%+v, %v), want RunDone with fix=skipped", done1, err)
		}

		// Edit only review's prompt (no added node IDs) and rerun with empty FromNodeID.
		devV2 := devV1.Clone()
		devV2.Nodes[4].Prompt = "REVIEW_V2"
		plan, err := PlanRerunWithGraph(done1, "", &devV2)
		if err != nil {
			t.Fatalf("PlanRerunWithGraph: %v", err)
		}
		if !plan.ResetIDs["review"] || plan.ResetIDs["fix"] || !plan.PreservedIDs["impl"] || !plan.PreservedIDs["test"] {
			t.Fatalf("unexpected plan for edited review prompt: %+v", plan)
		}
		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, Graph: &devV2}); err != nil {
			t.Fatalf("RerunFromNode: %v", err)
		}
		done2, err := eng.Wait(ctx, r1.ID)
		if err != nil || done2.Status != RunDone {
			t.Fatalf("rerun = (%+v, %v)", done2, err)
		}
		if done2.Nodes["review"].Output != "review-v2-out" || done2.Nodes["fix"].Status != NodeSkipped {
			t.Fatalf("unexpected outputs: review=%+v fix=%+v", done2.Nodes["review"], done2.Nodes["fix"])
		}
		mu.Lock()
		defer mu.Unlock()
		if calls["impl"] != 1 || calls["test"] != 1 || calls["fix"] != 0 || calls["review-v2"] != 1 {
			t.Fatalf("unexpected execution counts: %+v", calls)
		}
	})

	t.Run("LoopPendingNodeProviderChangeClearsStaleSessionID", func(t *testing.T) {
		var mu sync.Mutex
		checkAttempt := 0
		var checkProviders []agent.Provider
		var checkSessionIDs []string
		agents := newFakeAgentRunner(func(sid, prompt string) (string, agent.Status) {
			mu.Lock()
			defer mu.Unlock()
			if strings.Contains(prompt, "CHECK") {
				checkAttempt++
				checkSessionIDs = append(checkSessionIDs, sid)
				if checkAttempt == 1 {
					return "check-failed", agent.StatusFailed
				}
				return "check-passed", agent.StatusDone
			}
			if strings.Contains(prompt, "FIX") {
				return "fixed", agent.StatusDone
			}
			return "done", agent.StatusDone
		})
		// Record which provider was requested for each check session.
		origNew := agents
		eng := NewEngine(EngineOptions{Agents: origNew})
		defer eng.Close()

		v1 := config.WorkflowGraph{
			ID: "wf-sync-6", Name: "Agent Loop",
			Nodes: []config.WorkflowNode{
				{ID: "in", Kind: config.NodeInput, Title: "Task"},
				{ID: "check", Kind: config.NodeAgent, Title: "Check", Provider: "codex", Prompt: "CHECK"},
				{ID: "fix", Kind: config.NodeAgent, Title: "Fix", Provider: "codex", Prompt: "FIX"},
				{ID: "finish", Kind: config.NodeAgent, Title: "Finish", Provider: "codex", Prompt: "FINISH"},
			},
			Edges: []config.WorkflowEdge{
				{ID: "e1", From: "in", To: "check"},
				{ID: "e2", From: "check", To: "fix", Condition: config.EdgeOnFailure},
				{ID: "e3", From: "fix", To: "check", Loop: true, MaxIterations: 2},
				{ID: "e4", From: "check", To: "finish", Condition: config.EdgeOnSuccess},
			},
		}
		r1, err := eng.Start(ctx, RunRequest{Graph: v1, Task: "loop check", Cwd: "/repo"})
		if err != nil {
			t.Fatal(err)
		}
		done1, err := eng.Wait(ctx, r1.ID)
		if err != nil || done1.Status != RunDone {
			t.Fatalf("initial loop run = (%+v, %v)", done1, err)
		}
		firstCheckSession := done1.Nodes["check"].SessionID
		if firstCheckSession == "" {
			t.Fatal("expected check node to record a SessionID")
		}

		// Update template: change check's provider from codex -> claude, then rerun from fix.
		v2 := v1.Clone()
		v2.Nodes[1].Provider = "claude"
		plan, err := PlanRerunWithGraph(done1, "fix", &v2)
		if err != nil {
			t.Fatalf("PlanRerunWithGraph: %v", err)
		}
		if !plan.LoopPendingIDs["check"] {
			t.Fatalf("expected check in LoopPendingIDs, got %+v", plan)
		}
		if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: r1.ID, FromNodeID: "fix", Graph: &v2}); err != nil {
			t.Fatalf("RerunFromNode: %v", err)
		}
		done2, err := eng.Wait(ctx, r1.ID)
		if err != nil || done2.Status != RunDone {
			t.Fatalf("rerun = (%+v, %v)", done2, err)
		}
		newCheckSession := done2.Nodes["check"].SessionID
		if newCheckSession == "" || newCheckSession == firstCheckSession {
			t.Fatalf("expected LoopPending check node to start a fresh session on provider change, old=%q new=%q", firstCheckSession, newCheckSession)
		}
		for _, s := range agents.Sessions() {
			if s.ID == newCheckSession {
				checkProviders = append(checkProviders, s.Provider)
			}
		}
		if len(checkProviders) != 1 || checkProviders[0] != agent.Claude {
			t.Fatalf("expected new check session provider=claude, got %v (sessions=%v)", checkProviders, checkSessionIDs)
		}
	})
}

func formatNodes(m map[string]*NodeState) map[string]NodeState {
	out := make(map[string]NodeState, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = *v
		}
	}
	return out
}
