package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestCronParseMatchAndNextAfter(t *testing.T) {
	cs, err := ParseCron("30 9 * * 1-5")
	if err != nil {
		t.Fatalf("ParseCron: %v", err)
	}
	// Tuesday 2026-12-01 09:30 matches; Sunday 2026-12-06 09:30 does not.
	tue := time.Date(2026, 12, 1, 9, 30, 0, 0, time.Local)
	sun := time.Date(2026, 12, 6, 9, 30, 0, 0, time.Local)
	if !cs.Matches(tue) {
		t.Fatal("expected Tuesday 09:30 to match 30 9 * * 1-5")
	}
	if cs.Matches(sun) {
		t.Fatal("expected Sunday 09:30 not to match weekdays")
	}
	next, ok := cs.NextAfter(time.Date(2026, 12, 5, 10, 0, 0, 0, time.Local)) // Saturday
	if !ok || next.Weekday() != time.Monday || next.Hour() != 9 || next.Minute() != 30 {
		t.Fatalf("NextAfter Saturday = %v (ok=%v), want Monday 09:30", next, ok)
	}

	step, err := ParseCron("*/15 * * * *")
	if err != nil {
		t.Fatalf("ParseCron step: %v", err)
	}
	if !step.Matches(time.Date(2026, 12, 1, 14, 45, 0, 0, time.Local)) || step.Matches(time.Date(2026, 12, 1, 14, 10, 0, 0, time.Local)) {
		t.Fatal("*/15 step match failed")
	}
	if _, err := ParseCron("bad cron"); err == nil {
		t.Fatal("expected error for invalid cron")
	}
}

func TestAutomationsPersistenceCRUD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "automations.json")
	st, err := OpenAutomations(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.Upsert(Automation{
		Name:     "Nightly tests",
		Schedule: "0 9 * * 1-5",
		Provider: agent.Codex,
		Cwd:      "/repo",
		Prompt:   "Run full test suite and report regressions",
		Worktree: true,
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if err := st.RecordRun(created.ID, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), "s-auto-1", nil); err != nil {
		t.Fatalf("RecordRun: %v", err)
	}

	reloaded, err := OpenAutomations(path)
	if err != nil {
		t.Fatal(err)
	}
	list := reloaded.List()
	if len(list) != 1 || list[0].LastSessionID != "s-auto-1" || !list[0].Worktree {
		t.Fatalf("reloaded = %+v", list)
	}
	if err := reloaded.SetEnabled(created.ID, false); err != nil {
		t.Fatal(err)
	}
	if reloaded.List()[0].Enabled {
		t.Fatal("expected disabled")
	}
	if err := reloaded.Delete(created.ID); err != nil {
		t.Fatal(err)
	}
	if len(reloaded.List()) != 0 {
		t.Fatal("expected empty after delete")
	}
}

// TestCronDayOfMonthOrDayOfWeek follows Vixie cron: when both day fields
// are restricted, a day matches when either does.
func TestCronDayOfMonthOrDayOfWeek(t *testing.T) {
	cs, err := ParseCron("30 4 1,15 * 5")
	if err != nil {
		t.Fatal(err)
	}
	at := func(day int) time.Time { return time.Date(2026, 12, day, 4, 30, 0, 0, time.Local) }
	if !cs.Matches(at(1)) { // Tuesday, the 1st
		t.Fatal("Dec 1 (day-of-month 1) should match")
	}
	if !cs.Matches(at(4)) { // Friday
		t.Fatal("Dec 4 (Friday) should match")
	}
	if cs.Matches(at(2)) { // Wednesday, the 2nd
		t.Fatal("Dec 2 should not match")
	}
	next, ok := cs.NextAfter(time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local))
	if !ok || !next.Equal(at(1)) {
		t.Fatalf("NextAfter Nov 30 = %v, want Dec 1 04:30", next)
	}
	next, ok = cs.NextAfter(at(1))
	if !ok || !next.Equal(at(4)) {
		t.Fatalf("NextAfter Dec 1 = %v, want Dec 4 04:30", next)
	}

	// When one day field is *, only the other restricts.
	onlyDow, err := ParseCron("0 0 * * 5")
	if err != nil {
		t.Fatal(err)
	}
	if onlyDow.Matches(time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)) {
		t.Fatal("0 0 * * 5 should not match a Tuesday")
	}
	onlyDom, err := ParseCron("0 0 15 * *")
	if err != nil {
		t.Fatal(err)
	}
	if onlyDom.Matches(time.Date(2026, 12, 4, 0, 0, 0, 0, time.Local)) {
		t.Fatal("0 0 15 * * should not match Dec 4")
	}
	// A stepped star still counts as * (Vixie): both must hold.
	stepped, err := ParseCron("0 0 */2 * 5")
	if err != nil {
		t.Fatal(err)
	}
	if stepped.Matches(time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)) { // odd day, Tuesday
		t.Fatal("0 0 */2 * 5 should not match Tuesday Dec 1")
	}
	if !stepped.Matches(time.Date(2026, 12, 11, 0, 0, 0, 0, time.Local)) { // Friday, day 11 (odd: */2 from 1)
		t.Fatal("0 0 */2 * 5 should match Friday Dec 11")
	}
}

// breakAutomationsPath points a store at a path that cannot be written.
func breakAutomationsPath(t *testing.T, a *Automations) {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.path = filepath.Join(blocker, "automations.json")
}

// TestAutomationsFailedSaveKeepsTheOldList rolls the in-memory list back
// when the write fails, so the scheduler never runs what was not saved.
func TestAutomationsFailedSaveKeepsTheOldList(t *testing.T) {
	st, err := OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := st.Upsert(Automation{Name: "Old", Schedule: "0 9 * * *", Cwd: "/repo", Prompt: "p", Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	before := st.List()
	breakAutomationsPath(t, st)

	if _, err := st.Upsert(Automation{Name: "New", Schedule: "* * * * *", Cwd: "/repo", Prompt: "p", Enabled: true}); err == nil {
		t.Fatal("Upsert (create) should fail")
	}
	changed := saved
	changed.Enabled = true
	if _, err := st.Upsert(changed); err == nil {
		t.Fatal("Upsert (update) should fail")
	}
	if err := st.SetEnabled(saved.ID, true); err == nil {
		t.Fatal("SetEnabled should fail")
	}
	if err := st.RecordRun(saved.ID, time.Now(), "s-1", nil); err == nil {
		t.Fatal("RecordRun should fail")
	}
	if err := st.Delete(saved.ID); err == nil {
		t.Fatal("Delete should fail")
	}
	after := st.List()
	if len(after) != len(before) || !reflect.DeepEqual(after[0], before[0]) {
		t.Fatalf("list after failed saves = %+v, want %+v", after, before)
	}
}

func TestAutomationsCircuitBreakerAndReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "automations.json")
	st, err := OpenAutomations(path)
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(Automation{
		Name:     "Nightly lint",
		Schedule: "0 2 * * *",
		Provider: agent.Claude,
		Cwd:      "/repo",
		Prompt:   "Run linter",
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	// Failures 1..4 keep the automation enabled and do not set PausedReason.
	for i := 1; i < MaxConsecutiveFailures; i++ {
		paused, err := st.RecordRunResult(job.ID, now.Add(time.Duration(i)*time.Minute), "", errors.New("boom"))
		if err != nil {
			t.Fatalf("failure %d: %v", i, err)
		}
		if paused {
			t.Fatalf("failure %d: expected autoPaused=false before threshold", i)
		}
		got := st.List()[0]
		if !got.Enabled || got.ConsecutiveFailures != i || got.PausedReason != "" {
			t.Fatalf("after failure %d: got = %+v", i, got)
		}
	}

	// Success before threshold resets consecutive failure counter.
	if paused, err := st.RecordRunResult(job.ID, now.Add(10*time.Minute), "s-ok", nil); err != nil || paused {
		t.Fatalf("success RecordRunResult = (%v, %v)", paused, err)
	}
	got := st.List()[0]
	if got.ConsecutiveFailures != 0 || got.LastError != "" || got.PausedReason != "" || !got.Enabled {
		t.Fatalf("after success: got = %+v", got)
	}

	// 5 consecutive failures trip the circuit breaker and persist across reload.
	for i := 1; i <= MaxConsecutiveFailures; i++ {
		paused, err := st.RecordRunResult(job.ID, now.Add(time.Duration(20+i)*time.Minute), "", errors.New("quota exceeded"))
		if err != nil {
			t.Fatalf("trip failure %d: %v", i, err)
		}
		wantPaused := i == MaxConsecutiveFailures
		if paused != wantPaused {
			t.Fatalf("trip failure %d: autoPaused=%v, want %v", i, paused, wantPaused)
		}
	}

	reloaded, err := OpenAutomations(path)
	if err != nil {
		t.Fatal(err)
	}
	got = reloaded.List()[0]
	if got.Enabled {
		t.Fatalf("expected automation to be auto-paused, got Enabled=true")
	}
	if got.ConsecutiveFailures != MaxConsecutiveFailures {
		t.Fatalf("ConsecutiveFailures = %d, want %d", got.ConsecutiveFailures, MaxConsecutiveFailures)
	}
	if !strings.Contains(got.PausedReason, "Auto-paused after 5 consecutive failures") || !strings.Contains(got.PausedReason, "quota exceeded") {
		t.Fatalf("PausedReason = %q", got.PausedReason)
	}

	// Re-enabling via SetEnabled clears consecutive failures and paused reason.
	if err := reloaded.SetEnabled(job.ID, true); err != nil {
		t.Fatal(err)
	}
	got = reloaded.List()[0]
	if !got.Enabled || got.ConsecutiveFailures != 0 || got.PausedReason != "" {
		t.Fatalf("after SetEnabled(true): got = %+v", got)
	}

	// Trip again via RecordCIRunResult and verify Upsert re-enable clears paused state.
	for i := 1; i <= MaxConsecutiveFailures; i++ {
		paused, err := reloaded.RecordCIRunResult(job.ID, int64(100+i), now.Add(time.Hour), "", errors.New("gh failed"))
		if err != nil {
			t.Fatalf("ci failure %d: %v", i, err)
		}
		if paused != (i == MaxConsecutiveFailures) {
			t.Fatalf("ci failure %d: autoPaused=%v", i, paused)
		}
	}
	got = reloaded.List()[0]
	if got.Enabled || got.PausedReason == "" {
		t.Fatalf("expected CI auto-pause, got %+v", got)
	}
	got.Enabled = true
	saved, err := reloaded.Upsert(got)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Enabled || saved.ConsecutiveFailures != 0 || saved.PausedReason != "" {
		t.Fatalf("after Upsert re-enable: got = %+v", saved)
	}
}

func TestAutomationsUniqueIDsOnRapidUpsert(t *testing.T) {
	st, err := OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		item, err := st.Upsert(Automation{
			Name:     "Job",
			Schedule: "0 9 * * *",
			Cwd:      "/repo",
			Prompt:   "run",
			Enabled:  true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if seen[item.ID] {
			t.Fatalf("duplicate automation ID generated: %q", item.ID)
		}
		seen[item.ID] = true
	}
}

func TestAutomationsHistoryCapAndUpsertPreservesState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "automations.json")
	st, err := OpenAutomations(path)
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(Automation{
		Name:         "Daily digest",
		Schedule:     "0 9 * * *",
		Cwd:          "/repo",
		Prompt:       "summarize changes",
		ReuseSession: true,
		Enabled:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := job.EffectivePermission(); got != agent.PermissionAuto {
		t.Fatalf("EffectivePermission = %q, want %q", got, agent.PermissionAuto)
	}

	var latestRunID string
	for i := 0; i < MaxAutomationHistory+5; i++ {
		runID, err := st.RecordRunStarted(job.ID, AutomationRun{
			StartedAt: time.Date(2026, 12, 10, 9, i, 0, 0, time.UTC),
			Trigger:   TriggerCron,
			SessionID: "sess-reused",
		})
		if err != nil {
			t.Fatal(err)
		}
		latestRunID = runID
	}
	if _, err := st.CompleteRunHistory(job.ID, latestRunID, "done", "All green", "", time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	got := st.List()[0]
	if len(got.History) != MaxAutomationHistory {
		t.Fatalf("History len = %d, want cap %d", len(got.History), MaxAutomationHistory)
	}
	if got.History[0].ID != latestRunID || got.History[0].Status != "done" || got.History[0].Summary != "All green" {
		t.Fatalf("latest history entry = %+v", got.History[0])
	}

	// Editing the automation via Upsert must preserve History and LastSessionID.
	edited, err := st.Upsert(Automation{
		ID:           job.ID,
		Name:         "Daily digest v2",
		Schedule:     "30 9 * * *",
		Cwd:          "/repo",
		Prompt:       "summarize changes thoroughly",
		Permission:   agent.PermissionEdit,
		ReuseSession: true,
		Enabled:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if edited.LastSessionID != "sess-reused" {
		t.Fatalf("Upsert lost LastSessionID = %q", edited.LastSessionID)
	}
	if len(edited.History) != MaxAutomationHistory {
		t.Fatalf("Upsert lost History len = %d, want %d", len(edited.History), MaxAutomationHistory)
	}
	if edited.EffectivePermission() != agent.PermissionEdit {
		t.Fatalf("edited EffectivePermission = %q, want edit", edited.EffectivePermission())
	}
}

func TestAutomationsHotReloadExternalEditsAndCorruptProtection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "automations.json")
	st, err := OpenAutomations(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(Automation{
		Name:     "Existing Job",
		Schedule: "0 9 * * *",
		Cwd:      "/repo-a",
		Prompt:   "check repo-a",
		Enabled:  true,
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate an external script appending a job using {"automations": [...]}
	// with omitted id and omitted enabled (should default to enabled=true and stable ext-* ID).
	extJSON := `{
  "automations": [
    {"id": "keep-me", "name": "Existing Job", "schedule": "0 9 * * *", "cwd": "/repo-a", "prompt": "check repo-a", "enabled": true},
    {"name": "External Script Job", "schedule": "*/15 * * * *", "cwd": "/repo-b", "prompt": "run audit"}
  ]
}`
	if err := os.WriteFile(path, []byte(extJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	list := st.List()
	if len(list) != 2 {
		t.Fatalf("hot-reloaded List() len = %d, want 2: %+v", len(list), list)
	}
	extJob := list[1]
	if extJob.Name != "External Script Job" || !extJob.Enabled || !strings.HasPrefix(extJob.ID, "ext-") {
		t.Fatalf("unexpected externally loaded job: %+v", extJob)
	}
	// Reloading again without file changes must keep the exact same deterministic fallback ID.
	if err := st.Reload(); err != nil {
		t.Fatal(err)
	}
	if gotID := st.List()[1].ID; gotID != extJob.ID {
		t.Fatalf("fallback ID drifted across reload: %q != %q", gotID, extJob.ID)
	}

	// Upserting another job from UI/MCP must NOT overwrite the externally added job.
	if _, err := st.Upsert(Automation{
		Name:     "UI Added Job",
		Schedule: "0 18 * * 1-5",
		Cwd:      "/repo-c",
		Prompt:   "evening wrap-up",
		Enabled:  true,
	}); err != nil {
		t.Fatal(err)
	}
	if got := st.List(); len(got) != 3 {
		t.Fatalf("after Upsert len = %d, want 3 (external job preserved)", len(got))
	}

	// Corrupting automations.json externally must block writes and preserve the file on disk.
	corrupt := `{"automations": [ broken json`
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = st.List()
	if st.LastLoadError() == "" {
		t.Fatal("expected LastLoadError to report malformed JSON")
	}
	if _, err := st.Upsert(Automation{
		Name:     "Blocked Write",
		Schedule: "0 10 * * *",
		Cwd:      "/repo",
		Prompt:   "nope",
		Enabled:  true,
	}); !errors.Is(err, ErrAutomationsUnreadable) {
		t.Fatalf("Upsert on corrupt file err = %v, want ErrAutomationsUnreadable", err)
	}
	rawDisk, err := os.ReadFile(path)
	if err != nil || string(rawDisk) != corrupt {
		t.Fatalf("corrupt file was modified on disk: %q (err=%v)", string(rawDisk), err)
	}

	// Fixing the file externally recovers cleanly on Reload / List.
	if err := os.WriteFile(path, []byte(extJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.Reload(); err != nil {
		t.Fatalf("Reload after fix: %v", err)
	}
	if st.LastLoadError() != "" {
		t.Fatalf("expected cleared LastLoadError after fix, got %q", st.LastLoadError())
	}
}

func TestAutomationsBatchImportDedupAndOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "automations.json")
	st, err := OpenAutomations(path)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := st.Upsert(Automation{
		ID:       "auto-1",
		Name:     "Daily Check",
		Schedule: "0 9 * * *",
		Cwd:      "/repo",
		Prompt:   "v1",
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordRunStarted(initial.ID, AutomationRun{
		StartedAt: time.Now().UTC(),
		Trigger:   TriggerCron,
		SessionID: "sess-1",
	}); err != nil {
		t.Fatal(err)
	}

	// Import 1 duplicate (by name+schedule+cwd) and 1 new job with overwrite=false.
	res, err := st.Import([]Automation{
		{Name: "Daily Check", Schedule: "0 9 * * *", Cwd: "/repo", Prompt: "v2", Enabled: true},
		{Name: "Weekly Audit", Schedule: "0 10 * * 1", Cwd: "/repo", Prompt: "audit", Enabled: true},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || res.Updated != 0 || res.Skipped != 1 {
		t.Fatalf("Import(overwrite=false) = %+v, want added=1 updated=0 skipped=1", res)
	}

	// Re-import with overwrite=true: updates Daily Check in-place and preserves History & LastSessionID.
	res2, err := st.Import([]Automation{
		{Name: "Daily Check", Schedule: "0 9 * * *", Cwd: "/repo", Prompt: "v2-updated", ReuseSession: true, Enabled: true},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Added != 0 || res2.Updated != 1 || res2.Skipped != 0 {
		t.Fatalf("Import(overwrite=true) = %+v, want added=0 updated=1 skipped=0", res2)
	}
	got := st.List()[0]
	if got.ID != "auto-1" || got.Prompt != "v2-updated" || !got.ReuseSession {
		t.Fatalf("updated job = %+v", got)
	}
	if got.LastSessionID != "sess-1" || len(got.History) != 1 {
		t.Fatalf("overwrite import lost runtime state: %+v", got)
	}
}

func TestCronNextAfterHalfHourTimezone(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+30*60) // UTC+05:30
	npt := time.FixedZone("NPT", 5*3600+45*60) // UTC+05:45

	cs, err := ParseCron("0 9 * * *")
	if err != nil {
		t.Fatal(err)
	}
	// Starting at 08:40 IST (hour 8 doesn't match 9): advancing hour must land on 09:00 IST, NOT 09:30 IST.
	afterIST := time.Date(2026, 12, 10, 8, 40, 0, 0, ist)
	nextIST, ok := cs.NextAfter(afterIST)
	if !ok {
		t.Fatal("NextAfter IST returned ok=false")
	}
	wantIST := time.Date(2026, 12, 10, 9, 0, 0, 0, ist)
	if !nextIST.Equal(wantIST) || nextIST.Hour() != 9 || nextIST.Minute() != 0 {
		t.Fatalf("NextAfter(IST 08:40) = %v, want %v", nextIST, wantIST)
	}

	cs15, err := ParseCron("15 10 * * *")
	if err != nil {
		t.Fatal(err)
	}
	afterNPT := time.Date(2026, 12, 10, 9, 50, 0, 0, npt)
	nextNPT, ok := cs15.NextAfter(afterNPT)
	if !ok {
		t.Fatal("NextAfter NPT returned ok=false")
	}
	wantNPT := time.Date(2026, 12, 10, 10, 15, 0, 0, npt)
	if !nextNPT.Equal(wantNPT) || nextNPT.Hour() != 10 || nextNPT.Minute() != 15 {
		t.Fatalf("NextAfter(NPT 09:50) = %v, want %v", nextNPT, wantNPT)
	}
}

func TestParseAutomationsJSONRejectsEmptyObjects(t *testing.T) {
	for _, raw := range []string{`{}`, `[{}]`, `{"unrelated": 123}`} {
		if items, err := ParseAutomationsJSON([]byte(raw)); err == nil {
			t.Fatalf("ParseAutomationsJSON(%s) = %+v, want error", raw, items)
		}
	}
	for _, raw := range []string{`[]`, `{"automations": []}`} {
		items, err := ParseAutomationsJSON([]byte(raw))
		if err != nil || len(items) != 0 {
			t.Fatalf("ParseAutomationsJSON(%s) = (%+v, %v), want empty nil err", raw, items, err)
		}
	}
}

func TestAutomationsReloadDuplicateIDCollisionLoop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "automations.json")
	raw := `[
  {"id": "dup", "name": "A", "schedule": "0 9 * * *", "cwd": "/repo", "prompt": "p1"},
  {"id": "dup-2", "name": "B", "schedule": "0 9 * * *", "cwd": "/repo", "prompt": "p2"},
  {"id": "dup", "name": "C", "schedule": "0 9 * * *", "cwd": "/repo", "prompt": "p3"},
  {"id": "dup", "name": "D", "schedule": "0 9 * * *", "cwd": "/repo", "prompt": "p4"}
]`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := OpenAutomations(path)
	if err != nil {
		t.Fatalf("OpenAutomations: %v", err)
	}
	list := st.List()
	if len(list) != 4 {
		t.Fatalf("len(list) = %d, want 4", len(list))
	}
	seen := map[string]bool{}
	for _, item := range list {
		if seen[item.ID] {
			t.Fatalf("duplicate ID after reload dedup: %q in %+v", item.ID, list)
		}
		seen[item.ID] = true
	}
}
