package config

import (
	"path/filepath"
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
