package view

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/tasks"
	"agent-desk/locales"
)

func TestTaskBoardProjectFilterDetailDrawerTransitionsAndSafeDelete(t *testing.T) {
	core := newFakeCore()
	core.sessions = append(core.sessions, agent.Snapshot{
		ID:       "sess-live",
		Title:    "Live worker",
		Provider: agent.Claude,
		Cwd:      "/work/alpha",
		Branch:   "feat/kanban-drawer",
		Status:   agent.StatusWorking,
	})
	m := NewModel(core)
	m.pickFolder = func() (string, error) { return "/work/picked-repo", nil }

	st := tasks.NewMemoryStore()
	tAlpha, _ := st.Save(tasks.Task{
		Title:      "Alpha API",
		ProjectDir: "/work/alpha",
		Provider:   agent.Claude,
		Status:     tasks.StatusReview,
		SessionID:  "sess-live",
		Worktree:   true,
	})
	tBeta, _ := st.Save(tasks.Task{
		Title:      "Beta UI",
		ProjectDir: "/work/beta",
		Provider:   agent.Codex,
		Status:     tasks.StatusDone,
	})
	tChild, _ := st.Save(tasks.Task{
		Title:      "Alpha Followup",
		ProjectDir: "/work/alpha",
		Provider:   agent.Claude,
		Status:     tasks.StatusTodo,
		DependsOn:  []string{tAlpha.ID},
	})
	m.SetTasksStore(st)
	tt := newTester(t, m)

	m.OpenTaskBoard()
	tt.Frame()

	// 1. Live linked-session badge shows Working + branch pill on card.
	if !tt.HasText(locales.StatusWorking()) || !tt.HasText("feat/kanban-drawer") {
		t.Fatalf("expected live session status & branch pill on card: %q", strings.Join(tt.Texts(), " | "))
	}

	// 2. Project filter pills: filter to alpha hides beta, All restores it.
	if err := tt.Click("Project: alpha"); err != nil {
		t.Fatalf("click alpha project filter: %v", err)
	}
	tt.Frame()
	if tt.HasText("Beta UI") || !tt.HasText("Alpha API") {
		t.Fatalf("alpha filter did not filter tasks: %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click("Project: All"); err != nil {
		t.Fatalf("click All filter: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Beta UI") {
		t.Fatalf("All filter did not restore Beta UI")
	}

	// 3. Backward transitions: Review -> In Progress ("Rework") and Done -> In Progress ("Reopen").
	if err := tt.Click("Rework Alpha API"); err != nil {
		t.Fatalf("click Rework: %v", err)
	}
	tt.Frame()
	if got, _ := st.ByID(tAlpha.ID); got.Status != tasks.StatusInProgress {
		t.Fatalf("after Rework, Alpha status = %q, want in_progress", got.Status)
	}

	if err := tt.Click("Reopen Beta UI"); err != nil {
		t.Fatalf("click Reopen: %v", err)
	}
	tt.Frame()
	if got, _ := st.ByID(tBeta.ID); got.Status != tasks.StatusInProgress {
		t.Fatalf("after Reopen, Beta status = %q, want in_progress", got.Status)
	}

	// 4. Open Task Detail Drawer on tAlpha and verify cycle exclusion (tChild depends on tAlpha, so tChild must NOT be offered as a dep of tAlpha).
	if err := tt.Click("Edit Alpha API"); err != nil {
		t.Fatalf("open task detail drawer: %v", err)
	}
	tt.Advance(time.Second)
	if !m.taskBoard.detailOpen {
		t.Fatal("expected detail drawer to be open")
	}
	if tt.HasText("Depend on Alpha Followup") {
		t.Fatal("cycle candidate Alpha Followup should not appear in Depends On list")
	}

	// Edit fields inside drawer: Title, Description, Folder via Choose…, Provider, DependsOn (Beta UI), Status -> Review.
	m.taskBoard.detailDraft.Title = "Alpha API v2"
	m.taskBoard.detailDraft.Description = "Updated multiline\ndescription"
	m.taskBoard.detailDraft.AutoStart = true
	tt.Frame()

	if err := tt.Click("Choose task folder"); err != nil {
		t.Fatalf("click Choose task folder: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Provider: " + providerName(agent.Codex)); err != nil {
		t.Fatalf("click Provider Codex: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Status: " + locales.TasksColReview()); err != nil {
		t.Fatalf("click Status Review: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Depend on Beta UI"); err != nil {
		t.Fatalf("toggle DependsOn Beta UI: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Save task"); err != nil {
		t.Fatalf("click Save task: %v", err)
	}
	tt.Advance(time.Second)

	if m.taskBoard.detailOpen {
		t.Fatal("detail drawer should close after save")
	}
	saved, ok := st.ByID(tAlpha.ID)
	if !ok {
		t.Fatal("saved task missing")
	}
	if saved.Title != "Alpha API v2" || saved.Description != "Updated multiline\ndescription" {
		t.Fatalf("saved title/desc mismatch: %+v", saved)
	}
	if saved.ProjectDir != "/work/picked-repo" {
		t.Fatalf("saved ProjectDir = %q, want /work/picked-repo", saved.ProjectDir)
	}
	if saved.Provider != agent.Codex || saved.Status != tasks.StatusReview || !saved.AutoStart {
		t.Fatalf("saved provider/status/autostart mismatch: %+v", saved)
	}
	if !slices.Contains(saved.DependsOn, tBeta.ID) {
		t.Fatalf("saved DependsOn = %v, want %q", saved.DependsOn, tBeta.ID)
	}
	_ = tChild

	// 5. 2-click delete confirmation on Beta UI.
	if err := tt.Click(locales.SquadsDelete() + " Beta UI"); err != nil {
		t.Fatalf("first delete click: %v", err)
	}
	tt.Frame()
	if _, stillThere := st.ByID(tBeta.ID); !stillThere {
		t.Fatal("first delete click should NOT immediately delete the task")
	}
	if !tt.HasText("Confirm?") {
		t.Fatalf("expected Confirm? button after first delete click: %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click("Confirm delete Beta UI"); err != nil {
		t.Fatalf("second confirm delete click: %v", err)
	}
	tt.Frame()
	if _, stillThere := st.ByID(tBeta.ID); stillThere {
		t.Fatal("second confirm click should delete the task")
	}

	// 6. Quick-add ergonomics: 'N' shortcut focuses quick-add input, typing + Enter submits.
	tt.Key(0, ui.KeyN)
	tt.Frame()
	tt.Type("Ship release notes")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	foundQuick := false
	for _, item := range st.List() {
		if item.Title == "Ship release notes" {
			foundQuick = true
			break
		}
	}
	if !foundQuick {
		t.Fatalf("expected N + type + Enter to create quick-add task; tasks = %+v", st.List())
	}
}

func TestSquadsLeadModelAndLaunchFolderEditing(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.pickFolder = func() (string, error) { return "/work/squad-target", nil }
	ps := config.NewMemoryProfilesStore()
	m.SetProfilesStore(ps)
	tt := newTester(t, m)

	m.OpenSquads()
	tt.Frame()

	// 1. Edit Code Reviewer profile and set Model.
	if err := tt.Click(locales.SquadsEdit() + " Code Reviewer"); err != nil {
		t.Fatalf("click Edit Code Reviewer: %v", err)
	}
	tt.Frame()
	if !m.squads.editingProfile {
		t.Fatal("expected profile editor to open")
	}
	m.squads.profileDraft.Model = "claude-sonnet-4-5"
	tt.Frame()
	if err := tt.Click(locales.SquadsSave()); err != nil {
		t.Fatalf("click Save profile: %v", err)
	}
	tt.Frame()
	prof, ok := ps.ProfileByID("profile:reviewer")
	if !ok || prof.Model != "claude-sonnet-4-5" {
		t.Fatalf("saved profile model = %q, want claude-sonnet-4-5", prof.Model)
	}
	if !tt.HasText("claude-sonnet-4-5") {
		t.Fatalf("expected saved model badge on profile card: %q", strings.Join(tt.Texts(), " | "))
	}

	// 2. Switch to Squads tab, choose Launch Folder, and edit LeadProfileID.
	if err := tt.Click(locales.SquadsTabSquads()); err != nil {
		t.Fatalf("switch to Squads tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Launch Folder") {
		t.Fatalf("expected visible Launch Folder selector on Squads tab: %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click("Choose squad folder"); err != nil {
		t.Fatalf("click Choose squad folder: %v", err)
	}
	tt.Frame()
	if m.squads.launchCwd != "/work/squad-target" {
		t.Fatalf("launchCwd = %q, want /work/squad-target", m.squads.launchCwd)
	}

	// Edit Feature Delivery Squad and change LeadProfileID to Test Verifier, then (None).
	if err := tt.Click(locales.SquadsEdit() + " Feature Delivery Squad"); err != nil {
		t.Fatalf("click Edit Feature Delivery Squad: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Lead: Test Verifier"); err != nil {
		t.Fatalf("select Lead Test Verifier: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.SquadsSave()); err != nil {
		t.Fatalf("save squad with new lead: %v", err)
	}
	tt.Frame()
	squads := ps.Squads()
	if len(squads) == 0 || squads[0].LeadProfileID != "profile:tester" {
		t.Fatalf("saved squad LeadProfileID = %+v, want profile:tester", squads)
	}

	// Verify (None) option also works.
	if err := tt.Click(locales.SquadsEdit() + " Feature Delivery Squad"); err != nil {
		t.Fatalf("re-open Edit Feature Delivery Squad: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Lead: (None)"); err != nil {
		t.Fatalf("select Lead (None): %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.SquadsSave()); err != nil {
		t.Fatalf("save squad with no lead: %v", err)
	}
	tt.Frame()
	squads = ps.Squads()
	if squads[0].LeadProfileID != "" {
		t.Fatalf("saved squad LeadProfileID = %q, want empty", squads[0].LeadProfileID)
	}
}
