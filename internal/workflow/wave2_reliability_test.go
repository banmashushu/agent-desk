package workflow

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
)

func TestPublishMonotonicOrderNeverOverwritesNewerOrTerminal(t *testing.T) {
	st, err := OpenRunStore(filepath.Join(t.TempDir(), "workflow-runs.json"))
	if err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(EngineOptions{Store: st})
	defer eng.Close()

	var mu sync.Mutex
	var observed []RunStatus
	unsub := eng.Subscribe(func(rec RunRecord) {
		mu.Lock()
		observed = append(observed, rec.Status)
		mu.Unlock()
	})
	defer unsub()

	doneRec := RunRecord{
		ID:     "run-mono-1",
		Status: RunDone,
		Nodes:  map[string]*NodeState{"in": {NodeID: "in", Status: NodeDone}},
	}
	staleRunning := RunRecord{
		ID:     "run-mono-1",
		Status: RunRunning,
		Nodes:  map[string]*NodeState{"in": {NodeID: "in", Status: NodeRunning}},
	}

	if !eng.publish(5, doneRec) {
		t.Fatal("expected rev 5 publish to succeed")
	}
	if eng.publish(4, staleRunning) {
		t.Fatal("expected stale rev 4 publish to be rejected")
	}
	if eng.publish(5, staleRunning) {
		t.Fatal("expected duplicate rev 5 publish to be rejected")
	}

	got, ok := st.Get("run-mono-1")
	if !ok || got.Status != RunDone {
		t.Fatalf("persisted status = %v (ok=%v), want RunDone", got.Status, ok)
	}
	mu.Lock()
	obs := append([]RunStatus(nil), observed...)
	mu.Unlock()
	if len(obs) != 1 || obs[0] != RunDone {
		t.Fatalf("subscriber observed %v, want [done]", obs)
	}

	// Concurrent out-of-order storm: final rev 20 is RunDone; earlier revs must
	// never overwrite rev 20 in RunStore or appear in subscribers after RunDone.
	var wg sync.WaitGroup
	var seenDone bool
	var outOfOrder bool
	unsub2 := eng.Subscribe(func(rec RunRecord) {
		if rec.ID != "run-mono-race" {
			return
		}
		mu.Lock()
		if seenDone && rec.Status != RunDone {
			outOfOrder = true
		}
		if rec.Status == RunDone {
			seenDone = true
		}
		mu.Unlock()
	})
	defer unsub2()

	for rev := uint64(1); rev <= 20; rev++ {
		wg.Add(1)
		go func(r uint64) {
			defer wg.Done()
			status := RunRunning
			if r == 20 {
				status = RunDone
			}
			eng.publish(r, RunRecord{
				ID:     "run-mono-race",
				Status: status,
				Nodes:  map[string]*NodeState{},
			})
		}(rev)
	}
	wg.Wait()

	gotRace, ok := st.Get("run-mono-race")
	if !ok || gotRace.Status != RunDone {
		t.Fatalf("concurrent persisted status = %v (ok=%v), want RunDone", gotRace.Status, ok)
	}
	mu.Lock()
	bad := outOfOrder
	mu.Unlock()
	if bad {
		t.Fatal("subscriber received non-terminal snapshot after RunDone")
	}
}

func TestRunStoreWriteErrorDoesNotDivergeMemoryFromDisk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "runs.json")
	st, err := OpenRunStore(path)
	if err != nil {
		t.Fatal(err)
	}
	initial := RunRecord{
		ID:     "run-1",
		Status: RunDone,
		Nodes:  map[string]*NodeState{},
	}
	if err := st.Save(initial); err != nil {
		t.Fatalf("initial Save: %v", err)
	}

	// Point st.path under a regular file so os.MkdirAll fails deterministically.
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	st.path = filepath.Join(blocker, "nested", "runs.json")
	st.mu.Unlock()

	if err := st.Save(RunRecord{ID: "run-2", Status: RunRunning, Nodes: map[string]*NodeState{}}); err == nil {
		t.Fatal("expected Save error on invalid parent path")
	}
	if _, found := st.Get("run-2"); found {
		t.Fatal("failed Save mutated in-memory RunStore")
	}

	if err := st.Delete("run-1"); err == nil {
		t.Fatal("expected Delete error on invalid parent path")
	}
	if _, found := st.Get("run-1"); !found {
		t.Fatal("failed Delete removed run-1 from in-memory RunStore")
	}

	removed, err := st.ClearTerminalRecordsExcept(nil)
	if err == nil {
		t.Fatal("expected ClearTerminalRecordsExcept error on invalid parent path")
	}
	if len(removed) != 0 {
		t.Fatalf("failed ClearTerminalRecordsExcept returned removed=%+v, want nil", removed)
	}
	if _, found := st.Get("run-1"); !found {
		t.Fatal("failed ClearTerminalRecordsExcept removed run-1 from in-memory RunStore")
	}
}

func TestDefaultShellRunnerCancelsGrandchildWithoutHang(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell process-group test")
	}

	t.Run("ContextCancelKillsGrandchild", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		started := make(chan struct{}, 1)
		done := make(chan int, 1)
		go func() {
			code := DefaultShellRunner(ctx, "", "sleep 30 & echo started; wait", nil, func(line string) {
				if strings.TrimSpace(line) == "started" {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			})
			done <- code
		}()

		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for shell to start")
		}
		cancel()

		select {
		case code := <-done:
			if code != -1 {
				t.Fatalf("canceled shell exit code = %d, want -1", code)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("DefaultShellRunner hung after context cancellation with background grandchild")
		}
	})

	t.Run("NormalExitKillsLingeringGrandchild", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var lines []string
		start := time.Now()
		code := DefaultShellRunner(ctx, "", "sleep 30 & echo finished", nil, func(line string) {
			lines = append(lines, line)
		})
		elapsed := time.Since(start)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("DefaultShellRunner took %v waiting on background grandchild", elapsed)
		}
		if !strings.Contains(strings.Join(lines, "\n"), "finished") {
			t.Fatalf("expected output to contain 'finished', got %v", lines)
		}
	})
}

func TestRunShellOpCapsOutputSize(t *testing.T) {
	chunk := strings.Repeat("a", 1024)
	shell := func(_ context.Context, _, _ string, _ []string, onLine func(string)) int {
		for range 400 {
			onLine(chunk)
		}
		return 0
	}
	eng := NewEngine(EngineOptions{Shell: shell})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "cap-shell",
		Name: "Cap Shell",
		Nodes: []config.WorkflowNode{
			{ID: "sh", Kind: config.NodeShell, Title: "Noisy", Command: "emit-lots"},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	started, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "cap", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil || final.Status != RunDone {
		t.Fatalf("Wait = (%s, %v), want RunDone", final.Status, err)
	}
	out := final.Nodes["sh"].Output
	if len(out) > maxShellOutputBytes+128 {
		t.Fatalf("shell output length = %d, exceeds cap %d", len(out), maxShellOutputBytes)
	}
	if !strings.Contains(out, "output truncated") {
		t.Fatalf("expected truncation marker in output tail, got %q", out[max(0, len(out)-80):])
	}
}

func TestNodeWorktreeMergeConflictMarksNodeFailedAndFailsRun(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	repoDir := initTestGitRepo(t, map[string]string{"shared.txt": "line1\norig\nline3\n"})
	wts := &gitx.Worktrees{Git: gitx.Git{Path: gitPath}, Root: filepath.Join(t.TempDir(), "wts")}

	var mu sync.Mutex
	sessionCwds := map[string]string{}
	deployRan := map[string]bool{}
	var bothReady sync.WaitGroup
	bothReady.Add(2)
	agents := newFakeAgentRunner(func(sid, prompt string) (string, agent.Status) {
		mu.Lock()
		cwd := sessionCwds[sid]
		mu.Unlock()
		switch {
		case strings.HasPrefix(prompt, "EDIT_A"):
			bothReady.Done()
			bothReady.Wait()
			_ = os.WriteFile(filepath.Join(cwd, "shared.txt"), []byte("line1\nA\nline3\n"), 0o600)
			return "edited A", agent.StatusDone
		case strings.HasPrefix(prompt, "EDIT_B"):
			bothReady.Done()
			bothReady.Wait()
			_ = os.WriteFile(filepath.Join(cwd, "shared.txt"), []byte("line1\nB\nline3\n"), 0o600)
			return "edited B", agent.StatusDone
		case strings.HasPrefix(prompt, "DEPLOY_A"):
			mu.Lock()
			deployRan["a"] = true
			mu.Unlock()
			return "deployed A", agent.StatusDone
		case strings.HasPrefix(prompt, "DEPLOY_B"):
			mu.Lock()
			deployRan["b"] = true
			mu.Unlock()
			return "deployed B", agent.StatusDone
		default:
			return "unexpected", agent.StatusFailed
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
		ID:       "conflict-fail",
		Name:     "Conflict Fail",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "a", Kind: config.NodeAgent, Title: "A", Provider: "codex", Worktree: true, Prompt: "EDIT_A"},
			{ID: "b", Kind: config.NodeAgent, Title: "B", Provider: "claude", Worktree: true, Prompt: "EDIT_B"},
			{ID: "deploy_a", Kind: config.NodeAgent, Title: "Deploy A", Provider: "codex", Prompt: "DEPLOY_A"},
			{ID: "deploy_b", Kind: config.NodeAgent, Title: "Deploy B", Provider: "codex", Prompt: "DEPLOY_B"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "a"},
			{ID: "e2", From: "in", To: "b"},
			{ID: "e3", From: "a", To: "deploy_a", Condition: config.EdgeOnSuccess},
			{ID: "e4", From: "b", To: "deploy_b", Condition: config.EdgeOnSuccess},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	started, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "conflict", Cwd: repoDir, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if final.Status != RunFailed {
		t.Fatalf("final.Status = %s, want RunFailed", final.Status)
	}
	failedID, doneID := "", ""
	for _, id := range []string{"a", "b"} {
		st := final.Nodes[id]
		if st.Status == NodeFailed && st.WorktreeMergeConflict != "" && st.WorktreeMergeErr != "" {
			failedID = id
		}
		if st.Status == NodeDone && st.WorktreeMerged {
			doneID = id
		}
	}
	if failedID == "" || doneID == "" {
		t.Fatalf("expected 1 NodeDone + 1 NodeFailed with conflict, got a=%+v b=%+v", final.Nodes["a"], final.Nodes["b"])
	}
	mu.Lock()
	failedDeployRan := deployRan[failedID]
	doneDeployRan := deployRan[doneID]
	mu.Unlock()
	if failedDeployRan {
		t.Fatalf("deploy_%s should NOT have run when branch %s failed with merge conflict", failedID, failedID)
	}
	if !doneDeployRan {
		t.Fatalf("deploy_%s should have run when branch %s merged cleanly", doneID, doneID)
	}
	_ = eng.DeleteRun(final.ID)
}

func TestLoopRetryPerNodeWorktreeNoDuplicateDiffConflict(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	repoDir := initTestGitRepo(t, map[string]string{"app.txt": "base\n"})
	wts := &gitx.Worktrees{Git: gitx.Git{Path: gitPath}, Root: filepath.Join(t.TempDir(), "wts")}
	st, err := OpenRunStore(filepath.Join(t.TempDir(), "runs.json"))
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	sessionCwds := map[string]string{}
	var seenCwds []string
	implAttempt := 0
	agents := newFakeAgentRunner(func(sid, prompt string) (string, agent.Status) {
		mu.Lock()
		cwd := sessionCwds[sid]
		implAttempt++
		attempt := implAttempt
		seenCwds = append(seenCwds, cwd)
		mu.Unlock()

		appFile := filepath.Join(cwd, "app.txt")
		cur, err := os.ReadFile(appFile)
		if err != nil {
			return err.Error(), agent.StatusFailed
		}
		if attempt == 1 {
			if err := os.WriteFile(appFile, []byte(string(cur)+"step1\n"), 0o600); err != nil {
				return err.Error(), agent.StatusFailed
			}
			return "wrote step1", agent.StatusDone
		}
		// Attempt 2 must see step1 already carried into its fresh worktree base.
		if !strings.Contains(string(cur), "step1") {
			return fmt.Sprintf("missing step1 in attempt 2 worktree: %q", string(cur)), agent.StatusFailed
		}
		if err := os.WriteFile(appFile, []byte(string(cur)+"step2\n"), 0o600); err != nil {
			return err.Error(), agent.StatusFailed
		}
		return "wrote step2", agent.StatusDone
	})
	runner := &cwdCapturingRunner{fakeAgentRunner: agents, onNew: func(id, cwd string) {
		mu.Lock()
		sessionCwds[id] = cwd
		mu.Unlock()
	}}

	testCalls := 0
	shell := func(_ context.Context, cwd, _ string, _ []string, onLine func(string)) int {
		mu.Lock()
		testCalls++
		mu.Unlock()
		raw, err := os.ReadFile(filepath.Join(cwd, "app.txt"))
		if err != nil {
			onLine("read err: " + err.Error())
			return 1
		}
		content := string(raw)
		if strings.Contains(content, "step1") && strings.Contains(content, "step2") {
			onLine("PASS")
			return 0
		}
		onLine("FAIL: need step2, got: " + content)
		return 1
	}

	eng := NewEngine(EngineOptions{Agents: runner, Worktrees: wts, Shell: shell, Store: st})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:       "loop-node-wt",
		Name:     "Loop Node WT",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "impl", Kind: config.NodeAgent, Title: "Impl", Provider: "codex", Worktree: true, Prompt: "IMPL {{iteration}}"},
			{ID: "test", Kind: config.NodeShell, Title: "Test", Command: "check-app"},
		},
		Edges: []config.WorkflowEdge{
			{ID: "e1", From: "in", To: "impl"},
			{ID: "e2", From: "impl", To: "test"},
			{ID: "e3", From: "test", To: "impl", Condition: config.EdgeOnFailure, Loop: true, MaxIterations: 2},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	started, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "loop wt", Cwd: repoDir, Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if final.Status != RunDone {
		t.Fatalf("final.Status = %s err=%q impl=%+v test=%+v", final.Status, final.Error, final.Nodes["impl"], final.Nodes["test"])
	}
	implSt := final.Nodes["impl"]
	if implSt.Attempts != 2 || !implSt.WorktreeMerged || implSt.WorktreeMergeConflict != "" {
		t.Fatalf("unexpected impl state: %+v", implSt)
	}
	raw, err := os.ReadFile(filepath.Join(final.WorktreeDir, "app.txt"))
	if err != nil || string(raw) != "base\nstep1\nstep2\n" {
		t.Fatalf("run worktree app.txt = %q (err=%v), want base+step1+step2", string(raw), err)
	}

	mu.Lock()
	cwds := append([]string(nil), seenCwds...)
	mu.Unlock()
	if len(cwds) != 2 || cwds[0] == cwds[1] {
		t.Fatalf("expected 2 distinct per-node worktrees across loop attempts, got %v", cwds)
	}
	// Old attempt-1 worktree should be cleaned up asynchronously.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cwds[0]); os.IsNotExist(err) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(cwds[0]); !os.IsNotExist(err) {
		t.Fatalf("attempt-1 per-node worktree %q was not cleaned up (err=%v)", cwds[0], err)
	}

	_ = eng.DeleteRun(final.ID)
}

func TestOrphanedNodeWorktreeCleanedOnStopRaceAndForceRemove(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	// Include a .worktreeinclude file so Create copies an untracked file into every worktree;
	// plain git worktree remove would refuse, requiring ForceRemove in removeUnusedWorktree.
	repoDir := initTestGitRepo(t, map[string]string{
		"main.go":          "package main\n",
		".gitignore":       ".env.local\n",
		".worktreeinclude": ".env.local\n",
	})
	if err := os.WriteFile(filepath.Join(repoDir, ".env.local"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wtRoot := filepath.Join(t.TempDir(), "wts")
	wts := &gitx.Worktrees{Git: gitx.Git{Path: gitPath}, Root: wtRoot}

	newSessStarted := make(chan string, 1)
	releaseNewSess := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseNewSess) }) }
	defer release()
	agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
		return "ok", agent.StatusDone
	})
	runner := &blockingNewSessionRunner{
		fakeAgentRunner: agents,
		onNew: func(cwd string) {
			newSessStarted <- cwd
			<-releaseNewSess
		},
	}

	eng := NewEngine(EngineOptions{Agents: runner, Worktrees: wts})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "orphan-stop",
		Name: "Orphan Stop",
		Nodes: []config.WorkflowNode{
			{ID: "w", Kind: config.NodeAgent, Title: "Work", Provider: "codex", Worktree: true, Prompt: "GO"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	started, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "t", Cwd: repoDir})
	if err != nil {
		t.Fatal(err)
	}

	var createdWT string
	select {
	case createdWT = <-newSessStarted:
	case <-ctx.Done():
		t.Fatal("timed out waiting for NewSession")
	}
	if _, err := os.Stat(createdWT); err != nil {
		t.Fatalf("expected created node worktree %q to exist: %v", createdWT, err)
	}

	// Stop the run while NewSession is in flight (between Create and r.mu.Lock in runAgentOp).
	eng.Stop(started.ID)
	release()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(createdWT); os.IsNotExist(err) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(createdWT); !os.IsNotExist(err) {
		t.Fatalf("orphaned node worktree %q still exists after Stop race (err=%v)", createdWT, err)
	}
	eng.Close()
	if active := eng.ActiveBackgroundOps(); active != 0 {
		t.Fatalf("expected 0 active background ops after Close(), got %d", active)
	}
}

type blockingNewSessionRunner struct {
	*fakeAgentRunner
	onNew func(cwd string)
}

func (b *blockingNewSessionRunner) NewSession(req app.NewSessionRequest) (string, error) {
	if b.onNew != nil {
		b.onNew(req.Cwd)
	}
	return b.fakeAgentRunner.NewSession(req)
}

func TestStopSilentAbortDoesNotReturnNonTerminalFromWait(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	shell := func(ctx context.Context, _, _ string, _ []string, _ func(string)) int {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return -1
		case <-release:
			return 0
		}
	}
	eng := NewEngine(EngineOptions{Shell: shell})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:   "stop-silent-abort",
		Name: "Stop Silent Abort",
		Nodes: []config.WorkflowNode{
			{ID: "sh", Kind: config.NodeShell, Title: "Wait", Command: "wait"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rec, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "t", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	// Simulate an in-flight Wait when stopSilentAndSnapshot runs and the rerun
	// then aborts via finalizeAbortedStop (e.g. PlanRerun error after quiescing).
	waitRes := make(chan struct {
		rec RunRecord
		err error
	}, 1)
	go func() {
		r, err := eng.Wait(ctx, rec.ID)
		waitRes <- struct {
			rec RunRecord
			err error
		}{r, err}
	}()
	time.Sleep(20 * time.Millisecond)

	eng.mu.Lock()
	ar := eng.runs[rec.ID]
	guard := &rerunGuard{done: make(chan struct{})}
	eng.rerunning[rec.ID] = guard
	eng.mu.Unlock()

	_ = ar.stopSilentAndSnapshot()
	ar.finalizeAbortedStop(true)

	eng.mu.Lock()
	delete(eng.rerunning, rec.ID)
	eng.mu.Unlock()
	close(guard.done)
	close(release)

	select {
	case res := <-waitRes:
		if res.err == nil && !res.rec.Status.Terminal() {
			t.Fatalf("Wait returned non-terminal status %s with err=nil", res.rec.Status)
		}
		if res.err != nil || res.rec.Status != RunStopped {
			t.Fatalf("Wait = (%s, %v), want (RunStopped, nil)", res.rec.Status, res.err)
		}
	case <-ctx.Done():
		t.Fatal("Wait timed out")
	}
}

func TestMergeRunAndRerunMutualExclusionAndStorePruning(t *testing.T) {
	st, err := OpenRunStore(filepath.Join(t.TempDir(), "runs.json"))
	if err != nil {
		t.Fatal(err)
	}
	mergeStarted := make(chan struct{}, 1)
	releaseMerge := make(chan struct{})
	wts := &gatingMergeWorktrees{
		mergeStarted: mergeStarted,
		releaseMerge: releaseMerge,
	}
	agents := newFakeAgentRunner(func(_, _ string) (string, agent.Status) {
		return "ok", agent.StatusDone
	})
	eng := NewEngine(EngineOptions{Agents: agents, Worktrees: wts, Store: st})
	defer eng.Close()

	graph := config.WorkflowGraph{
		ID:       "prune-merge",
		Name:     "Prune Merge",
		Worktree: true,
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task"},
			{ID: "a", Kind: config.NodeAgent, Title: "A", Provider: "codex"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "a"}},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	started, err := eng.Start(ctx, RunRequest{Graph: graph, Task: "t", Cwd: t.TempDir(), Worktree: true})
	if err != nil {
		t.Fatal(err)
	}
	final, err := eng.Wait(ctx, started.ID)
	if err != nil || final.Status != RunDone {
		t.Fatalf("Wait = (%s, %v), want RunDone", final.Status, err)
	}

	// Terminal run should be pruned from eng.runs when Store is configured.
	eng.mu.Lock()
	_, stillInRuns := eng.runs[final.ID]
	eng.mu.Unlock()
	if stillInRuns {
		t.Fatal("expected terminal run to be pruned from Engine.runs when Store is configured")
	}
	if got, ok := eng.Get(final.ID); !ok || got.Status != RunDone {
		t.Fatalf("eng.Get after prune = (%v, %v), want RunDone", got.Status, ok)
	}

	// Start MergeRun and verify concurrent RerunFromNode is rejected cleanly.
	mergeErrCh := make(chan error, 1)
	go func() {
		_, err := eng.MergeRun(ctx, final.ID)
		mergeErrCh <- err
	}()
	select {
	case <-mergeStarted:
	case <-ctx.Done():
		t.Fatal("timed out waiting for MergeRun to start")
	}

	if _, err := eng.RerunFromNode(ctx, RerunRequest{RunID: final.ID, FromNodeID: "a"}); err == nil || !strings.Contains(err.Error(), "merging") {
		t.Fatalf("expected merging conflict error from RerunFromNode, got %v", err)
	}
	close(releaseMerge)
	if err := <-mergeErrCh; err != nil {
		t.Fatalf("MergeRun: %v", err)
	}

	// Concurrent Close calls must be race-free.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			eng.Close()
		}()
	}
	wg.Wait()
}

type gatingMergeWorktrees struct {
	trackingWorktrees
	mergeStarted chan struct{}
	releaseMerge chan struct{}
}

func (g *gatingMergeWorktrees) Merge(_ context.Context, _ gitx.Worktree, _ string) (int, error) {
	select {
	case g.mergeStarted <- struct{}{}:
	default:
	}
	<-g.releaseMerge
	return 1, nil
}
