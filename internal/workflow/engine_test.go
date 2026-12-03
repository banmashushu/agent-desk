package workflow

import (
	"context"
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

func formatNodes(m map[string]*NodeState) map[string]NodeState {
	out := make(map[string]NodeState, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = *v
		}
	}
	return out
}
