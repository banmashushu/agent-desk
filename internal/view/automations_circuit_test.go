package view

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestAutomationsCircuitBreakerUIAndActions(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Upsert(config.Automation{
		Name:     "Nightly lint",
		Schedule: "0 9 * * 1-5",
		Provider: agent.Claude,
		Cwd:      "/repo",
		Prompt:   "Run lint",
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Automations = st
	ranPaused := 0
	m.SetAutomationRunner(func(_ context.Context, j config.Automation) (string, error) {
		ranPaused++
		return "", nil
	})
	tt := newTester(t, m)

	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i := 1; i <= 3; i++ {
		if err := st.RecordRun(job.ID, now.Add(time.Duration(i)*time.Minute), "", errors.New("rate limit")); err != nil {
			t.Fatal(err)
		}
	}

	m.OpenAutomations()
	tt.Frame()

	// 3/5 failures badge is visible, not yet Auto-Paused.
	if !tt.HasText("3/5 failures") {
		t.Fatalf("expected 3/5 failures badge, texts=%q", tt.Texts())
	}
	if tt.HasText("Auto-Paused") {
		t.Fatalf("did not expect Auto-Paused tag before 5th failure, texts=%q", tt.Texts())
	}

	// Push to 5 consecutive failures -> trips circuit breaker.
	for i := 4; i <= config.MaxConsecutiveFailures; i++ {
		if err := st.RecordRun(job.ID, now.Add(time.Duration(i)*time.Minute), "", errors.New("rate limit")); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame()

	if !tt.HasText("Auto-Paused") {
		t.Fatalf("expected Auto-Paused tag after 5 failures, texts=%q", tt.Texts())
	}
	if !tt.HasText("5/5 failures") {
		t.Fatalf("expected 5/5 failures badge, texts=%q", tt.Texts())
	}
	foundReason := false
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Auto-paused after 5 consecutive failures") && strings.Contains(txt, "rate limit") {
			foundReason = true
			break
		}
	}
	if !foundReason {
		t.Fatalf("expected PausedReason banner, texts=%q", tt.Texts())
	}

	// "Run Now" button remains clickable even while auto-paused.
	if err := tt.Click(locales.AutomationsRunNow() + " " + job.ID); err != nil {
		t.Fatalf("expected Run Now clickable while paused: %v", err)
	}
	tt.Frame()
	if ranPaused != 1 {
		t.Fatalf("ranPaused = %d, want 1", ranPaused)
	}

	// Re-open modal if needed and click Enable to clear paused state cleanly.
	if !m.autoDlg.open {
		m.OpenAutomations()
		tt.Frame()
	}
	if err := tt.Click(locales.ConnectorsEnable() + " " + job.ID); err != nil {
		t.Fatalf("click Enable failed: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()

	got := st.List()[0]
	if !got.Enabled || got.ConsecutiveFailures != 0 || got.PausedReason != "" {
		t.Fatalf("after Enable click: got = %+v", got)
	}
	if tt.HasText("Auto-Paused") || tt.HasText("5/5 failures") {
		t.Fatalf("expected Auto-Paused and failure badge cleared after re-enable, texts=%q", tt.Texts())
	}
}
