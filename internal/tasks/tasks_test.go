package tasks

import (
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

func TestTaskStoreDependenciesAndAutoUnlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t1, err := st.Save(Task{
		Title:    "Design auth schema",
		Provider: agent.Claude,
		Worktree: true,
	})
	if err != nil {
		t.Fatalf("Save t1: %v", err)
	}
	t2, err := st.Save(Task{
		Title:     "Implement OAuth endpoints",
		Provider:  agent.Codex,
		Worktree:  true,
		DependsOn: []string{t1.ID},
		AutoStart: true,
	})
	if err != nil {
		t.Fatalf("Save t2: %v", err)
	}
	if got := st.BlockedCount(t2); got != 1 {
		t.Fatalf("BlockedCount(t2) = %d, want 1", got)
	}

	unblocked, err := st.SetStatus(t1.ID, StatusDone)
	if err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	if len(unblocked) != 1 || unblocked[0].ID != t2.ID {
		t.Fatalf("unblocked = %+v, want [%s]", unblocked, t2.ID)
	}
	// Calling SetStatus(t1.ID, StatusDone) a second time must be a no-op and
	// must not re-trigger downstream auto-start tasks.
	again, err := st.SetStatus(t1.ID, StatusDone)
	if err != nil || len(again) != 0 {
		t.Fatalf("duplicate SetStatus(done) = (%+v, %v), want (nil, nil)", again, err)
	}
	if got := st.BlockedCount(t2); got != 0 {
		t.Fatalf("BlockedCount(t2) after t1 done = %d, want 0", got)
	}

	// Reload from disk.
	st2, err := Open(path)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	if len(st2.List()) != 2 {
		t.Fatalf("reloaded tasks = %d, want 2", len(st2.List()))
	}
}
