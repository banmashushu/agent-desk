package schedule

import (
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
)

func TestStorePersistenceAndRunnerDispatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduled-resumes.json")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
	if err := st.Upsert(Entry{
		ID:        "e1",
		SessionID: "s1",
		Provider:  agent.Claude,
		Kind:      KindQuotaResume,
		Prompt:    "Continue where you left off.",
		FireAt:    now.Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("Upsert e1: %v", err)
	}
	if err := st.Upsert(Entry{
		ID:        "e2",
		SessionID: "s2",
		Provider:  agent.Codex,
		Kind:      KindScheduled,
		Prompt:    "Run nightly build",
		FireAt:    now.Add(-1 * time.Second),
	}); err != nil {
		t.Fatalf("Upsert e2: %v", err)
	}

	// Reload from disk and verify persistence.
	st2, err := Open(path)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	if got := len(st2.List()); got != 2 {
		t.Fatalf("reloaded entries = %d, want 2", got)
	}

	var sent []string
	runner := NewRunner(st2, func(e Entry) (bool, error) {
		sent = append(sent, e.SessionID+":"+e.Prompt)
		return false, nil
	}, nil)
	runner.now = func() time.Time { return now }
	runner.Tick()

	if len(sent) != 1 || sent[0] != "s2:Run nightly build" {
		t.Fatalf("dispatched = %v, want only s2", sent)
	}
	if got := len(st2.List()); got != 1 || st2.List()[0].ID != "e1" {
		t.Fatalf("remaining entries = %+v, want only e1", st2.List())
	}
}

func TestDetectQuotaExhaustionUsesProviderResetWindow(t *testing.T) {
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
	reset := now.Add(42 * time.Minute)
	snap := agent.Snapshot{
		ID:       "s1",
		Provider: agent.Claude,
		Status:   agent.StatusFailed,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Implement daemon"},
			{Kind: agent.ItemNote, Text: "HTTP 429: rate limit exceeded"},
		},
	}
	quotas := []quota.Snapshot{
		{
			Provider:  agent.Claude,
			Available: true,
			Windows:   []quota.Window{{Kind: quota.FiveHour, UsedPercent: 100, ResetsAt: reset}},
		},
	}
	fireAt, reason, ok := DetectQuotaExhaustion(snap, quotas, now)
	if !ok {
		t.Fatal("expected quota exhaustion to be detected")
	}
	if reason == "" {
		t.Fatal("expected non-empty reason")
	}
	if !fireAt.Equal(reset.Add(15 * time.Second)) {
		t.Fatalf("fireAt = %v, want %v", fireAt, reset.Add(15*time.Second))
	}
}
