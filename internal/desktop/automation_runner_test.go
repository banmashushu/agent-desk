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

// TestAutomationRunDefaultsToAutoAndRespectsExplicitPermission verifies that
// unattended scheduled jobs default to PermissionAuto even when interactive
// settings/projects default to Ask/Plan, while still honoring an explicit
// per-automation permission override.
func TestAutomationRunDefaultsToAutoAndRespectsExplicitPermission(t *testing.T) {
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
		{"codex defaults to auto for unattended run", config.Automation{ID: "a", Provider: agent.Codex, Cwd: "/repo", Prompt: "p"}, agent.PermissionAuto},
		{"claude defaults to auto even in plan project", config.Automation{ID: "b", Provider: agent.Claude, Cwd: "/plan-project", Prompt: "p"}, agent.PermissionAuto},
		{"explicit plan override is honored", config.Automation{ID: "c", Provider: agent.Claude, Cwd: "/repo", Prompt: "p", Permission: agent.PermissionPlan}, agent.PermissionPlan},
		{"explicit ask override is honored", config.Automation{ID: "d", Provider: agent.Codex, Cwd: "/repo", Prompt: "p", Permission: agent.PermissionAsk}, agent.PermissionAsk},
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

type reuseAutoCore struct {
	dotAutoCore
	permUpdates []agent.Permission
}

func (c *reuseAutoCore) SetPermission(_ string, p agent.Permission) error {
	c.mu.Lock()
	c.permUpdates = append(c.permUpdates, p)
	c.mu.Unlock()
	return nil
}

func TestAutomationReuseSessionAndPersistentRunHistory(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(config.Automation{
		Name:         "Hourly health check",
		Schedule:     "0 * * * *",
		Provider:     agent.Claude,
		Cwd:          "/repo",
		Prompt:       "Check service health",
		ReuseSession: true,
		Enabled:      true,
	})
	if err != nil {
		t.Fatal(err)
	}

	core := &reuseAutoCore{dotAutoCore: dotAutoCore{posted: make(chan string, 4)}}
	sched := newAutomationScheduler(st, core, nil, nil, nil)
	t1 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	sched.now = func() time.Time { return t1 }

	// Run #1 creates the dedicated session and records history.
	core.update(agent.Snapshot{ID: "s-auto-1", Status: agent.StatusWorking, Permission: agent.PermissionAuto})
	sid1, err := sched.RunJob(context.Background(), job)
	if err != nil || sid1 != "s-auto-1" {
		t.Fatalf("run 1: sid=%q err=%v", sid1, err)
	}
	// Finish run #1 and verify history transitions running -> done with summary.
	t1Done := t1.Add(45 * time.Second)
	sched.now = func() time.Time { return t1Done }
	core.update(agent.Snapshot{
		ID:         "s-auto-1",
		Status:     agent.StatusDone,
		Permission: agent.PermissionEdit, // simulate user changing permission later
		Items:      []agent.Item{{Kind: agent.ItemAgent, Text: "All services healthy (run 1)"}},
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hist := st.List()[0].History
		if len(hist) == 1 && hist[0].Status == "done" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	hist1 := st.List()[0].History
	if len(hist1) != 1 || hist1[0].Status != "done" || hist1[0].Summary != "All services healthy (run 1)" {
		t.Fatalf("history after run 1 = %+v", hist1)
	}

	// Run #2 reuses the SAME session, restores PermissionAuto, and appends a 2nd history entry.
	t2 := t1.Add(time.Hour)
	sched.now = func() time.Time { return t2 }
	sid2, err := sched.RunJob(context.Background(), st.List()[0])
	if err != nil || sid2 != "s-auto-1" {
		t.Fatalf("run 2: sid=%q err=%v", sid2, err)
	}
	core.fakeAutoCore.mu.Lock()
	createdCount := len(core.created)
	sentCount := len(core.sent)
	core.fakeAutoCore.mu.Unlock()
	if createdCount != 1 {
		t.Fatalf("expected reused session (createdCount=1), got %d", createdCount)
	}
	if sentCount != 2 {
		t.Fatalf("expected 2 sent prompts, got %d", sentCount)
	}
	core.mu.Lock()
	perms := append([]agent.Permission(nil), core.permUpdates...)
	core.mu.Unlock()
	if len(perms) != 1 || perms[0] != agent.PermissionAuto {
		t.Fatalf("expected reused session permission upgraded to auto, got %v", perms)
	}

	// Complete run #2 with a new assistant item.
	core.update(agent.Snapshot{
		ID:         "s-auto-1",
		Status:     agent.StatusDone,
		Permission: agent.PermissionAuto,
		Items: []agent.Item{
			{Kind: agent.ItemAgent, Text: "All services healthy (run 1)"},
			{Kind: agent.ItemAgent, Text: "All services healthy (run 2)"},
		},
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hist := st.List()[0].History
		if len(hist) == 2 && hist[0].Status == "done" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	hist2 := st.List()[0].History
	if len(hist2) != 2 || hist2[0].Summary != "All services healthy (run 2)" || hist2[1].Summary != "All services healthy (run 1)" {
		t.Fatalf("history after run 2 = %+v", hist2)
	}

	// Editing the automation must preserve run history and LastSessionID.
	edited := st.List()[0]
	edited.Prompt = "Updated prompt"
	edited.History = nil
	edited.LastSessionID = ""
	if _, err := st.Upsert(edited); err != nil {
		t.Fatalf("Upsert edit: %v", err)
	}
	afterEdit := st.List()[0]
	if afterEdit.Prompt != "Updated prompt" || afterEdit.LastSessionID != "s-auto-1" || len(afterEdit.History) != 2 {
		t.Fatalf("edit lost runtime state: %+v", afterEdit)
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

func TestAutomationCircuitBreakerTripsOnRuntimeSessionFailures(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(config.Automation{
		Name:     "Runtime failure test",
		Schedule: "* * * * *",
		Provider: agent.Claude,
		Cwd:      "/repo",
		Prompt:   "Run job",
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	core := &dotAutoCore{posted: make(chan string, 8)}
	var (
		mu      sync.Mutex
		notices []notice
	)
	sched := newAutomationScheduler(st, core, nil, nil, nil).withNotifier(func(n notice) {
		mu.Lock()
		notices = append(notices, n)
		mu.Unlock()
	})
	base := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

	for i := 1; i <= config.MaxConsecutiveFailures; i++ {
		sched.now = func() time.Time { return base.Add(time.Duration(i) * time.Minute) }
		core.update(agent.Snapshot{ID: "s-auto-1", Status: agent.StatusWorking})
		if _, err := sched.RunJob(context.Background(), st.List()[0]); err != nil {
			t.Fatalf("attempt %d launch failed: %v", i, err)
		}
		// Launching must NOT wipe previous consecutive failures before watcher completes.
		if got := st.List()[0]; got.ConsecutiveFailures != i-1 {
			t.Fatalf("attempt %d immediately after launch: ConsecutiveFailures = %d, want %d", i, got.ConsecutiveFailures, i-1)
		}
		core.update(agent.Snapshot{
			ID:     "s-auto-1",
			Status: agent.StatusFailed,
			Items:  []agent.Item{{Kind: agent.ItemAgent, Text: "runtime error"}},
		})
		sched.waitWatchers()
		got := st.List()[0]
		if got.ConsecutiveFailures != i {
			t.Fatalf("attempt %d after failure: ConsecutiveFailures = %d, want %d", i, got.ConsecutiveFailures, i)
		}
	}

	paused := st.List()[0]
	if paused.Enabled || paused.PausedReason == "" {
		t.Fatalf("expected auto-paused after %d runtime failures, got %+v", config.MaxConsecutiveFailures, paused)
	}
	mu.Lock()
	noticeCount := len(notices)
	mu.Unlock()
	if noticeCount != 1 {
		t.Fatalf("expected 1 auto-pause notice, got %d", noticeCount)
	}

	// Subsequent successful manual run completes with StatusDone and resets circuit breaker.
	core.update(agent.Snapshot{ID: "s-auto-1", Status: agent.StatusWorking})
	if _, err := sched.RunNow(context.Background(), job.ID); err != nil {
		t.Fatalf("RunNow after pause: %v", err)
	}
	core.update(agent.Snapshot{
		ID:     "s-auto-1",
		Status: agent.StatusDone,
		Items:  []agent.Item{{Kind: agent.ItemAgent, Text: "recovered"}},
	})
	sched.waitWatchers()
	recovered := st.List()[0]
	if recovered.ConsecutiveFailures != 0 || recovered.PausedReason != "" || recovered.LastError != "" {
		t.Fatalf("expected reset after successful completion, got %+v", recovered)
	}
}

func TestAutomationReuseSessionDoesNotExitEarlyOnUserPrompt(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(config.Automation{
		Name:         "Reused session check",
		Schedule:     "0 * * * *",
		Provider:     agent.Claude,
		Cwd:          "/repo",
		Prompt:       "Check status",
		ReuseSession: true,
		Enabled:      true,
	})
	if err != nil {
		t.Fatal(err)
	}

	core := &reuseAutoCore{dotAutoCore: dotAutoCore{posted: make(chan string, 4)}}
	sched := newAutomationScheduler(st, core, nil, nil, nil)
	sched.now = func() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC) }

	// Run 1 finishes with [ItemUser, ItemAgent("run 1 summary")].
	core.update(agent.Snapshot{ID: "s-auto-1", Status: agent.StatusWorking, Permission: agent.PermissionAuto})
	if _, err := sched.RunJob(context.Background(), job); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	core.update(agent.Snapshot{
		ID:         "s-auto-1",
		Status:     agent.StatusDone,
		Permission: agent.PermissionAuto,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Check status"},
			{Kind: agent.ItemAgent, Text: "run 1 summary"},
		},
	})
	sched.waitWatchers()

	// Run 2 reuses the session; immediately after Send(), only the new ItemUser is appended
	// while Status is still StatusDone from run 1. Watcher MUST NOT exit prematurely.
	if _, err := sched.RunJob(context.Background(), st.List()[0]); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	core.update(agent.Snapshot{
		ID:         "s-auto-1",
		Status:     agent.StatusDone,
		Permission: agent.PermissionAuto,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Check status"},
			{Kind: agent.ItemAgent, Text: "run 1 summary"},
			{Kind: agent.ItemUser, Text: "Check status"},
		},
	})
	time.Sleep(40 * time.Millisecond)
	mid := st.List()[0].History
	if len(mid) != 2 || mid[0].Status != "running" {
		t.Fatalf("run 2 exited prematurely on user prompt item: %+v", mid)
	}

	// Now the agent produces the new reply -> run 2 completes with run 2 summary.
	core.update(agent.Snapshot{
		ID:         "s-auto-1",
		Status:     agent.StatusDone,
		Permission: agent.PermissionAuto,
		Items: []agent.Item{
			{Kind: agent.ItemUser, Text: "Check status"},
			{Kind: agent.ItemAgent, Text: "run 1 summary"},
			{Kind: agent.ItemUser, Text: "Check status"},
			{Kind: agent.ItemAgent, Text: "run 2 summary"},
		},
	})
	sched.waitWatchers()
	done := st.List()[0].History
	if len(done) != 2 || done[0].Status != "done" || done[0].Summary != "run 2 summary" {
		t.Fatalf("run 2 final history = %+v, want done with 'run 2 summary'", done)
	}
}

func TestAutomationMissingSessionMarksInterruptedAndNilEnginesReturnErrors(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(config.Automation{
		Name:     "Disappearing session",
		Schedule: "0 9 * * *",
		Provider: agent.Claude,
		Cwd:      "/repo",
		Prompt:   "Run",
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	core := &dotAutoCore{posted: make(chan string, 4)}
	sched := newAutomationScheduler(st, core, nil, nil, nil)
	core.update(agent.Snapshot{ID: "s-auto-1", Status: agent.StatusWorking})
	if _, err := sched.RunJob(context.Background(), job); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	// Session vanishes mid-run -> history must be marked "interrupted", never stranded "running".
	core.update()
	sched.waitWatchers()
	hist := st.List()[0].History
	if len(hist) != 1 || hist[0].Status != "interrupted" {
		t.Fatalf("expected interrupted history after session vanished, got %+v", hist)
	}

	// Nil workflow engine / CI source must return explicit errors instead of falling through to single session.
	plainCore := &fakeAutoCore{}
	noWfSched := newAutomationScheduler(st, plainCore, nil, nil, nil)
	if _, err := noWfSched.RunJob(context.Background(), config.Automation{
		Name:       "WF Job",
		WorkflowID: "dev-loop",
		Cwd:        "/repo",
		Prompt:     "do work",
	}); err == nil {
		t.Fatal("expected explicit error when wfEngine is nil for WorkflowID job")
	}
	if _, err := noWfSched.RunJob(context.Background(), config.Automation{
		Name:    "CI Job",
		Trigger: config.TriggerGitHubCIFailure,
		Cwd:     "/repo",
	}); err == nil {
		t.Fatal("expected explicit error when ciSource/wfEngine is nil for CI trigger job")
	}
	if len(plainCore.created) != 0 {
		t.Fatalf("expected no single-session fallback when engines are nil, created=%+v", plainCore.created)
	}
}
