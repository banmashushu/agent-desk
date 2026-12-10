package session

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestDeleteArchivedWaitsForLeavingActor(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))

	gate := make(chan struct{})
	agentSide.mu.Lock()
	agentSide.closeGate = gate
	agentSide.mu.Unlock()

	if err := h.m.Archive(id); err != nil {
		t.Fatal(err)
	}

	delErr := make(chan error, 1)
	go func() {
		delErr <- h.m.DeleteArchived(id)
	}()

	// While the leaving actor is still finishing shutdown, DeleteArchived must
	// block in waitLeaving rather than racing with a.log.Close / store state.
	select {
	case err := <-delErr:
		t.Fatalf("DeleteArchived returned while leaving actor was still stopping: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(gate)

	select {
	case err := <-delErr:
		if err != nil {
			t.Fatalf("DeleteArchived failed after leaving actor stopped: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("DeleteArchived did not finish after releasing leaving actor")
	}

	if len(h.m.Archived()) != 0 {
		t.Fatalf("archived = %+v, want empty", h.m.Archived())
	}
}

func TestImportWaitsForLeavingActorAndReturnsErrImportArchived(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	agentSide := h.sendAndStart(id, "hello")
	agentSide.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))

	gate := make(chan struct{})
	agentSide.mu.Lock()
	agentSide.closeGate = gate
	agentSide.mu.Unlock()

	if err := h.m.Archive(id); err != nil {
		t.Fatal(err)
	}

	type importRes struct {
		id  string
		err error
	}
	resCh := make(chan importRes, 1)
	go func() {
		gotID, err := h.m.Import(agent.ExternalSession{
			Provider:   agent.Codex,
			ProviderID: "prov-1",
			Title:      "external",
			Cwd:        "/repo",
		})
		resCh <- importRes{id: gotID, err: err}
	}()

	// Import must wait for the leaving actor rather than returning the evicted ID.
	select {
	case res := <-resCh:
		t.Fatalf("Import returned while actor was still leaving: id=%q err=%v", res.id, res.err)
	case <-time.After(50 * time.Millisecond):
	}

	close(gate)

	select {
	case res := <-resCh:
		if !errors.Is(res.err, ErrImportArchived) || res.id != "" {
			t.Fatalf("Import = (%q, %v), want (\"\", ErrImportArchived)", res.id, res.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Import did not finish after releasing leaving actor")
	}
}

func TestForkPreservesEnvTextAndServiceTier(t *testing.T) {
	h := newHarness(t)
	srcID, err := h.m.Create(Spec{
		Provider:    agent.Codex,
		Cwd:         "/repo",
		Title:       "original",
		ServiceTier: "priority",
		Env:         []string{"FOO=bar", "OPENAI_BASE_URL=https://example.test"},
	})
	if err != nil {
		t.Fatal(err)
	}

	forkID, err := h.m.Fork(srcID)
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}

	snap := h.session(forkID, func(s agent.Snapshot) bool { return s.ID == forkID })
	if snap.ServiceTier != "priority" {
		t.Fatalf("fork ServiceTier = %q, want %q", snap.ServiceTier, "priority")
	}
	wantEnv := []string{"FOO=bar", "OPENAI_BASE_URL=https://example.test"}
	if !slices.Equal(snap.Env, wantEnv) {
		t.Fatalf("fork Env = %v, want %v", snap.Env, wantEnv)
	}

	// Verify persisted SessionMeta carries both fields too (actor persists asynchronously on startup).
	deadline := time.Now().Add(5 * time.Second)
	for {
		var found bool
		for _, sm := range h.store.List() {
			if sm.ID == forkID {
				found = true
				if sm.ServiceTier != "priority" {
					t.Fatalf("stored ServiceTier = %q, want priority", sm.ServiceTier)
				}
				if sm.EnvText != "FOO=bar\nOPENAI_BASE_URL=https://example.test" {
					t.Fatalf("stored EnvText = %q", sm.EnvText)
				}
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("forked session %q not found in store", forkID)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestForkCleansUpTranscriptLogWhenManagerClosed(t *testing.T) {
	h := newHarness(t)
	srcID := h.newSession()
	if err := h.m.Record(srcID, []agent.Item{{ID: "n1", Kind: agent.ItemNote, Text: "note"}}); err != nil {
		t.Fatal(err)
	}
	h.session(srcID, func(s agent.Snapshot) bool { return len(s.Items) == 1 })

	beforeFiles, err := filepath.Glob(filepath.Join(h.dir, "sessions", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}

	// Simulate Manager closing right after Fork looks up the actor, so OpenLog/
	// Append/Close write the new .jsonl file and m.add returns nil (ErrClosed).
	h.m.mu.Lock()
	h.m.closed = true
	h.m.mu.Unlock()
	t.Cleanup(func() {
		h.m.mu.Lock()
		h.m.closed = false
		h.m.mu.Unlock()
	})

	if _, err := h.m.Fork(srcID); !errors.Is(err, agent.ErrClosed) {
		t.Fatalf("Fork on closed manager = %v, want ErrClosed", err)
	}

	afterFiles, err := filepath.Glob(filepath.Join(h.dir, "sessions", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(beforeFiles, afterFiles) {
		t.Fatalf("orphaned fork log left on disk: before=%v after=%v", beforeFiles, afterFiles)
	}
}

func TestCompactSkipsWhenContextCanceledAfterAcquireSlot(t *testing.T) {
	h := newHarness(t)
	id := h.newSession()
	a, err := h.m.actor(id)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Run handle(cmdCompact) directly on a fresh actor with a canceled context;
	// after acquireSubprocessSlot returns, it must bail out before compact(ctx).
	if done := a.handle(ctx, cmdCompact{}); done {
		t.Fatal("handle(cmdCompact) returned done=true")
	}
	if a.cancelStart != nil {
		t.Fatal("compact started a session despite canceled context")
	}
	if a.meta.Status == agent.StatusWorking {
		t.Fatal("compact moved session to StatusWorking despite canceled context")
	}
	if a.hasLiveProc() {
		t.Fatal("markStarting() liveProc was not cleared after canceled acquireSubprocessSlot")
	}
}
