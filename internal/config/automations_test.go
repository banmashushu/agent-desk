package config

import (
	"os"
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
	if len(after) != len(before) || after[0] != before[0] {
		t.Fatalf("list after failed saves = %+v, want %+v", after, before)
	}
}
