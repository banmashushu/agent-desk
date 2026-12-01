package main

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
)

type fakeAutoCore struct {
	mu      sync.Mutex
	created []app.NewSessionRequest
	renamed []string
	sent    []string
}

func (f *fakeAutoCore) NewSession(req app.NewSessionRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, req)
	return "s-auto-1", nil
}

func (f *fakeAutoCore) Rename(_, title string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renamed = append(f.renamed, title)
	return nil
}

func (f *fakeAutoCore) Send(_, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, text)
	return nil
}

func TestAutomationSchedulerFiresOncePerMatchingMinute(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(config.Automation{
		Name:     "Morning check",
		Schedule: "0 9 * * *",
		Provider: agent.Claude,
		Cwd:      "/repo",
		Prompt:   "Run tests",
		Worktree: true,
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	core := &fakeAutoCore{}
	sched := newAutomationScheduler(st, core, nil)
	fireTime := time.Date(2026, 12, 1, 9, 0, 10, 0, time.Local)
	sched.now = func() time.Time { return fireTime }

	// Two ticks within the same minute fire only once.
	sched.tick(context.Background(), fireTime)
	sched.tick(context.Background(), fireTime.Add(30*time.Second))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		core.mu.Lock()
		n := len(core.sent)
		core.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	core.mu.Lock()
	defer core.mu.Unlock()
	if len(core.created) != 1 || !core.created[0].Worktree || len(core.sent) != 1 || core.sent[0] != "Run tests" {
		t.Fatalf("created=%+v sent=%+v", core.created, core.sent)
	}
	list := st.List()
	if len(list) != 1 || list[0].ID != job.ID || list[0].LastSessionID != "s-auto-1" {
		t.Fatalf("recorded run = %+v", list)
	}
}
