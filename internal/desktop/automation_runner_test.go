package desktop

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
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
	newErr  error
	sendErr error
}

func (f *fakeAutoCore) NewSession(req app.NewSessionRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.newErr != nil {
		return "", f.newErr
	}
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
	if f.sendErr != nil {
		return f.sendErr
	}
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
	sched := newAutomationScheduler(st, core, nil, nil, nil)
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

// TestAutomationRunUsesTheNewSessionPermission starts scheduled and
// "Run now" sessions with the permission a manually created session for
// that provider and folder gets: the project's, else the settings'.
func TestAutomationRunUsesTheNewSessionPermission(t *testing.T) {
	dir := t.TempDir()
	settings, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	next := settings.Get()
	next.CodexPermission = agent.PermissionAsk
	if err := settings.Save(next); err != nil {
		t.Fatal(err)
	}
	envs, err := config.OpenEnvironments(filepath.Join(dir, "environments.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envs.Save(config.Environment{Path: "/plan-project", Permission: agent.PermissionPlan}); err != nil {
		t.Fatal(err)
	}
	st, err := config.OpenAutomations(filepath.Join(dir, "automations.json"))
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		job  config.Automation
		want agent.Permission
	}{
		{"codex follows the settings", config.Automation{ID: "a", Provider: agent.Codex, Cwd: "/repo", Prompt: "p"}, agent.PermissionAsk},
		{"claude in a plan project", config.Automation{ID: "b", Provider: agent.Claude, Cwd: "/plan-project", Prompt: "p"}, agent.PermissionPlan},
	}
	for _, tc := range cases {
		core := &fakeAutoCore{}
		sched := newAutomationScheduler(st, core, nil, settings, envs)
		if _, err := sched.RunJob(context.Background(), tc.job); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(core.created) != 1 || core.created[0].Permission != tc.want {
			t.Fatalf("%s: created = %+v, want permission %q", tc.name, core.created, tc.want)
		}
	}
}

func TestAutomationCircuitBreakerNotifiesAndRunNowStillWorks(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(config.Automation{
		Name:     "Nightly build",
		Schedule: "* * * * *",
		Provider: agent.Claude,
		Cwd:      "/repo",
		Prompt:   "Run build",
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	core := &fakeAutoCore{newErr: errors.New("provider offline")}
	var (
		mu      sync.Mutex
		notices []notice
	)
	sched := newAutomationScheduler(st, core, nil, nil, nil).withNotifier(func(n notice) {
		mu.Lock()
		notices = append(notices, n)
		mu.Unlock()
	})
	baseTime := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	sched.now = func() time.Time { return baseTime }

	// Fail 4 times: stays enabled, no auto-pause notification yet.
	for i := 1; i < config.MaxConsecutiveFailures; i++ {
		if _, err := sched.RunJob(context.Background(), job); err == nil {
			t.Fatalf("attempt %d: expected error", i)
		}
	}
	mu.Lock()
	if len(notices) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 notices before 5th failure, got %+v", notices)
	}
	mu.Unlock()
	if got := st.List()[0]; !got.Enabled || got.ConsecutiveFailures != config.MaxConsecutiveFailures-1 {
		t.Fatalf("before threshold: got = %+v", got)
	}

	// 5th failure trips circuit breaker, auto-pauses, and notifies the user.
	if _, err := sched.RunJob(context.Background(), job); err == nil {
		t.Fatal("5th attempt: expected error")
	}
	mu.Lock()
	gotNotices := append([]notice(nil), notices...)
	mu.Unlock()
	if len(gotNotices) != 1 {
		t.Fatalf("expected 1 auto-pause notice, got %+v", gotNotices)
	}
	if !strings.Contains(gotNotices[0].Title, "Nightly build") || !strings.Contains(gotNotices[0].Body, "5 consecutive failures") {
		t.Fatalf("unexpected notice: %+v", gotNotices[0])
	}
	paused := st.List()[0]
	if paused.Enabled || paused.PausedReason == "" || paused.ConsecutiveFailures != config.MaxConsecutiveFailures {
		t.Fatalf("after 5th failure: got = %+v", paused)
	}

	// Scheduled ticks skip the auto-paused job even once the provider recovers.
	core.mu.Lock()
	core.newErr = nil
	core.mu.Unlock()
	sched.tick(context.Background(), baseTime.Add(5*time.Minute))
	time.Sleep(30 * time.Millisecond)
	core.mu.Lock()
	sentAfterTick := len(core.sent)
	core.mu.Unlock()
	if sentAfterTick != 0 {
		t.Fatalf("paused job should not fire on scheduled tick, sent=%d", sentAfterTick)
	}

	// Manual RunNow still executes while paused and resets failure state on success.
	sid, err := sched.RunNow(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("RunNow while paused failed: %v", err)
	}
	if sid != "s-auto-1" {
		t.Fatalf("RunNow sid = %q, want s-auto-1", sid)
	}
	afterManual := st.List()[0]
	if afterManual.ConsecutiveFailures != 0 || afterManual.PausedReason != "" || afterManual.LastError != "" {
		t.Fatalf("after successful RunNow: got = %+v", afterManual)
	}
}
