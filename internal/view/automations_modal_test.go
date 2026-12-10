package view

import (
	"context"
	"errors"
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
	m.SetExternalAutomationsLoader(func() ([]config.ExternalAutomation, error) { return nil, nil })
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
	m.SetExternalAutomationsLoader(func() ([]config.ExternalAutomation, error) { return nil, nil })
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

func TestAutomationsModalExternalFederatedViewAndImport(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	midplatformDir := filepath.Join(t.TempDir(), "midplatform")
	harborDir := filepath.Join(t.TempDir(), "harbor")
	extTasks := []config.ExternalAutomation{
		{
			Source:       config.ExternalSourceCodex,
			ID:           "automation-2",
			Name:         "Daily Midplatform Board",
			Schedule:     "0 9 * * *",
			RawSchedule:  "FREQ=DAILY;BYHOUR=9;BYMINUTE=0;BYSECOND=0",
			Provider:     agent.Codex,
			Permission:   agent.PermissionAuto,
			Cwd:          midplatformDir,
			Prompt:       "Sync Jira board",
			Enabled:      true,
			Status:       "ACTIVE",
			ReuseSession: true,
			LastRunAt:    now,
			ThreadID:     "thr-codex-1",
			Runs: []config.ExternalAutomationRun{
				{
					ID:         "turn-9",
					StartedAt:  now,
					FinishedAt: now.Add(90 * time.Second),
					Status:     "done",
					Decision:   "NOTIFY",
					Summary:    "3 tasks completed",
					FullText:   "3 tasks completed\n- YAAS-101\n- YAAS-102",
					SessionID:  "thr-codex-1",
					Cwd:        midplatformDir,
				},
			},
		},
		{
			Source:     config.ExternalSourceClaude,
			ID:         "jira-pr",
			Name:       "Sync PR Labels",
			Schedule:   "0 10 * * *",
			Provider:   agent.Claude,
			Permission: agent.PermissionAuto,
			Cwd:        harborDir,
			Prompt:     "Update PR labels from Jira",
			Enabled:    true,
			Status:     "ACTIVE",
			LastRunAt:  now.Add(time.Hour),
			Runs: []config.ExternalAutomationRun{
				{
					ID:        "claude-run-7",
					StartedAt: now.Add(time.Hour),
					Status:    "done",
					Summary:   "No PR label changes",
					FullText:  "No PR label changes",
					SessionID: "claude-run-7",
					Cwd:       harborDir,
				},
			},
		},
	}

	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Automations = st
	m.SetExternalAutomationsLoader(func() ([]config.ExternalAutomation, error) {
		return extTasks, nil
	})
	tt := newTester(t, m)

	m.OpenAutomations()
	tt.Frame()

	// Both Codex and Claude external cards should appear immediately in the federated view.
	if !tt.HasText("Daily Midplatform Board") || !tt.HasText("Sync PR Labels") {
		t.Fatalf("expected external automation cards in modal; texts=%q", tt.Texts())
	}

	// Expand Codex external run history and view full message text.
	if err := tt.Click("ext-history codex:automation-2"); err != nil {
		t.Fatalf("click ext-history: %v", err)
	}
	tt.Frame()
	if !tt.HasText("3 tasks completed") {
		t.Fatalf("expected Codex run summary; texts=%q", tt.Texts())
	}
	if err := tt.Click("ext-run-detail codex:automation-2:0:turn-9"); err != nil {
		t.Fatalf("expand run detail: %v", err)
	}
	tt.Frame()
	if !tt.HasText("YAAS-101") {
		t.Fatalf("expected expanded full text; texts=%q", tt.Texts())
	}

	// Import Codex task into Agent Desk (starts paused to avoid double-running).
	if err := tt.Click("import codex:automation-2"); err != nil {
		t.Fatalf("import single external task: %v", err)
	}
	tt.Frame()
	list := st.List()
	if len(list) != 1 || list[0].ExternalSource != config.ExternalSourceCodex || list[0].ExternalID != "automation-2" || list[0].Enabled {
		t.Fatalf("imported automation = %+v", list)
	}

	// Import remaining external tasks with Import All button.
	if err := tt.Click("import-all-external"); err != nil {
		t.Fatalf("click import-all: %v", err)
	}
	tt.Frame()
	list = st.List()
	if len(list) != 2 {
		t.Fatalf("after import-all len = %d, want 2: %+v", len(list), list)
	}

	// Clicking "Open chat" on Claude run imports/opens that external session and closes modal.
	if err := tt.Click("ext-history claude:jira-pr"); err != nil {
		t.Fatalf("open claude ext-history: %v", err)
	}
	tt.Frame()
	if err := tt.Click("ext-run-open claude:jira-pr:0:claude-run-7"); err != nil {
		t.Fatalf("click ext-run-open: %v", err)
	}
	tt.Frame()
	if m.autoDlg.open {
		t.Fatal("expected automations modal to close after opening external session")
	}
}

func TestAutomationsModalFindImportedStrictAndUniqueRunKeys(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Manual automation with the exact same Name and Provider as an external task.
	manual, err := st.Upsert(config.Automation{
		Name:     "Daily Digest",
		Schedule: "0 8 * * *",
		Provider: agent.Codex,
		Cwd:      "/repo/manual",
		Prompt:   "My manual prompt",
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	ext := config.ExternalAutomation{
		Source:   config.ExternalSourceCodex,
		ID:       "codex-digest",
		Name:     "Daily Digest",
		Schedule: "0 9 * * *",
		Provider: agent.Codex,
		Cwd:      "/repo/codex",
		Prompt:   "External codex prompt",
		Enabled:  true,
		Runs: []config.ExternalAutomationRun{
			{ID: "dup-turn", StartedAt: now.Add(time.Hour), Status: "done", Summary: "Run A", FullText: "Detail A"},
			{ID: "dup-turn", StartedAt: now, Status: "done", Summary: "Run B", FullText: "Detail B"},
		},
	}

	// findImportedAutomation must NOT match the manual job by name+provider.
	if got, ok := findImportedAutomation(st.List(), ext); ok {
		t.Fatalf("findImportedAutomation falsely matched manual job %+v", got)
	}

	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Automations = st
	m.SetExternalAutomationsLoader(func() ([]config.ExternalAutomation, error) {
		return []config.ExternalAutomation{ext}, nil
	})
	tt := newTester(t, m)
	m.OpenAutomations()
	tt.Frame()

	// Both duplicate-ID runs must render with distinct keys and expand independently.
	if err := tt.Click("ext-history codex:codex-digest"); err != nil {
		t.Fatalf("open ext-history: %v", err)
	}
	tt.Frame()
	if err := tt.Click("ext-run-detail codex:codex-digest:1:dup-turn"); err != nil {
		t.Fatalf("expand second duplicate-ID run: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Detail B") || tt.HasText("Detail A") {
		t.Fatalf("expected only second run detail expanded, texts=%q", tt.Texts())
	}

	// Importing the external task must NOT clobber the manual job.
	if err := tt.Click("import codex:codex-digest"); err != nil {
		t.Fatalf("import external: %v", err)
	}
	tt.Frame()
	list := st.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 automations (manual preserved + imported added), got %+v", list)
	}
	if list[0].ID != manual.ID || list[0].Prompt != "My manual prompt" {
		t.Fatalf("manual job was modified: %+v", list[0])
	}
}

func TestAutomationsModalImportAllSkipsInvalidAndShowsExtErr(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Automations = st
	m.SetExternalAutomationsLoader(func() ([]config.ExternalAutomation, error) {
		return nil, errors.New("external scan boom")
	})
	tt := newTester(t, m)
	m.OpenAutomations()
	tt.Frame()
	if !tt.HasText("external scan boom") {
		t.Fatalf("expected extErr alert to render, texts=%q", tt.Texts())
	}

	// Now load 1 invalid (empty prompt & description) + 1 valid external task and click Import All.
	m.SetExternalAutomationsLoader(func() ([]config.ExternalAutomation, error) {
		return []config.ExternalAutomation{
			{Source: config.ExternalSourceClaude, ID: "bad-empty", Name: "Empty Prompt", Schedule: "0 9 * * *", Provider: agent.Claude, Cwd: "/repo"},
			{Source: config.ExternalSourceClaude, ID: "good-one", Name: "Valid Task", Schedule: "0 9 * * *", Provider: agent.Claude, Cwd: "/repo", Prompt: "run checks"},
		}, nil
	})
	m.OpenAutomations()
	tt.Frame()
	if err := tt.Click("import-all-external"); err != nil {
		t.Fatalf("click import-all-external: %v", err)
	}
	tt.Frame()
	list := st.List()
	if len(list) != 1 || list[0].ExternalID != "good-one" {
		t.Fatalf("expected valid item imported while invalid skipped, got %+v", list)
	}
}

func TestAutomationsModalOpenExternalSessionGuards(t *testing.T) {
	st, err := config.OpenAutomations(filepath.Join(t.TempDir(), "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Automations = st
	m.SetExternalAutomationsLoader(func() ([]config.ExternalAutomation, error) { return nil, nil })
	m.OpenAutomations()

	// 1. Non-absolute cwd must be rejected without closing modal.
	m.openExternalAutomationSession(agent.Claude, "ext-rel", "../escape", "Bad Cwd")
	if !m.autoDlg.open {
		t.Fatal("expected modal to remain open when non-absolute cwd is rejected")
	}

	// 2. Stale async completion after modal close must be ignored.
	var queued []func()
	m.post = func(fn func()) { queued = append(queued, fn) }
	m.background = func(fn func()) { fn() }
	prevSel := m.selected
	m.openExternalAutomationSession(agent.Claude, "ext-async", "/repo/valid", "Async Task")
	// User closes modal before async UI callback runs.
	m.autoDlg.open = false
	for _, fn := range queued {
		fn()
	}
	if m.selected != prevSel {
		t.Fatalf("stale async completion changed selected session from %q to %q", prevSel, m.selected)
	}
}
