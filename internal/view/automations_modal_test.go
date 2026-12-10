package view

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestAutomationsModalCreateToggleAndRunNow(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Automations = st
	ranJob := ""
	m.SetAutomationRunner(func(_ context.Context, job config.Automation) (string, error) {
		ranJob = job.Name
		return "s-claude", nil
	})
	tt := newTester(t, m)

	m.OpenAutomations()
	tt.Frame()

	// Create a new scheduled automation.
	if err := tt.Click(locales.AutomationsNew()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	m.autoDlg.name = "Daily regression check"
	m.autoDlg.schedule = "0 9 * * 1-5"
	m.autoDlg.cwd = "/repo"
	m.autoDlg.prompt = "Run go test ./..."
	tt.Frame()
	if err := tt.Click(locales.AutomationsSave()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	list := st.List()
	if len(list) != 1 || list[0].Name != "Daily regression check" || !list[0].Worktree {
		t.Fatalf("saved automations = %+v", list)
	}

	// Click Run Now -> triggers runner and closes modal.
	if err := tt.Click(locales.AutomationsRunNow() + " " + list[0].ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if ranJob != "Daily regression check" {
		t.Fatalf("ranJob = %q", ranJob)
	}
	if list[0].EffectivePermission() != agent.PermissionAuto {
		t.Fatalf("default permission = %q, want auto", list[0].EffectivePermission())
	}
}

func TestAutomationsModalEditAndHistoryDrawer(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	job, err := st.Upsert(config.Automation{
		Name:         "Nightly audit",
		Schedule:     "0 9 * * *",
		Provider:     agent.Claude,
		Permission:   agent.PermissionAuto,
		ReuseSession: true,
		Cwd:          "/repo",
		Prompt:       "Audit repo",
		Enabled:      true,
		History: []config.AutomationRun{
			{
				ID:         "arun-1",
				StartedAt:  now,
				FinishedAt: now.Add(30 * time.Second),
				Trigger:    config.TriggerCron,
				Status:     "done",
				SessionID:  "s-claude",
				Summary:    "All checks passed cleanly",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Automations = st
	tt := newTester(t, m)

	m.OpenAutomations()
	tt.Frame()

	// Reuse session badge and History (1) button appear on the card.
	if !tt.HasText(locales.AutomationsReuseBadge()) {
		t.Fatalf("expected reuse badge on card; texts=%q", tt.Texts())
	}
	if err := tt.Click("history " + job.ID); err != nil {
		t.Fatalf("toggle history: %v", err)
	}
	tt.Frame()
	if !tt.HasText("All checks passed cleanly") {
		t.Fatalf("expected history summary after expanding; texts=%q", tt.Texts())
	}

	// Edit job and verify history is preserved on save.
	if err := tt.Click("edit " + job.ID); err != nil {
		t.Fatalf("click edit: %v", err)
	}
	tt.Frame()
	m.autoDlg.prompt = "Audit repo thoroughly"
	tt.Frame()
	if err := tt.Click(locales.AutomationsSave()); err != nil {
		t.Fatalf("save edited automation: %v", err)
	}
	tt.Frame()
	updated := st.List()[0]
	if updated.Prompt != "Audit repo thoroughly" || len(updated.History) != 1 {
		t.Fatalf("after edit: %+v", updated)
	}
}
