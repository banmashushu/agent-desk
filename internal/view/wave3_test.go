package view

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/tasks"
	"agent-desk/locales"
)

func TestWave3TaskBoardDependencyAutoStart(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	st := tasks.NewMemoryStore()
	t1, _ := st.Save(tasks.Task{Title: "Write API contract", Provider: agent.Claude, ProjectDir: "/tmp"})
	t2, _ := st.Save(tasks.Task{
		Title:      "Build client SDK",
		Provider:   agent.Codex,
		ProjectDir: "/tmp",
		DependsOn:  []string{t1.ID},
		AutoStart:  true,
	})
	m.SetTasksStore(st)
	tt := newTester(t, m)

	if err := tt.Click(locales.TasksNavTitle()); err != nil {
		t.Fatalf("open Task Board: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Write API contract") || !tt.HasText(locales.TasksBlockedBy("1")) {
		t.Fatalf("expected tasks & blocked badge: %q", strings.Join(tt.Texts(), " | "))
	}

	// Completing t1 should auto-start dependent task t2!
	if err := tt.Click(locales.TasksMarkDone() + " Write API contract"); err != nil {
		t.Fatalf("complete t1: %v", err)
	}
	tt.Frame()

	got2, _ := st.ByID(t2.ID)
	if got2.Status != tasks.StatusInProgress || got2.SessionID == "" {
		t.Fatalf("dependent task t2 did not auto-start: %+v", got2)
	}
}

func TestWave3MultiAccountPoolSwitch(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	accts := config.NewMemoryAccountsStore()
	_, _ = accts.Save(config.Account{Name: "Company", Provider: agent.Claude, ConfigDir: "/tmp/corp"})
	_, _ = accts.Save(config.Account{Name: "Personal", Provider: agent.Claude, ConfigDir: "/tmp/home"})
	m.SetAccountsStore(accts)
	tt := newTester(t, m)

	if !tt.HasText("Company") {
		t.Fatalf("expected active account name in status bar: %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click(locales.AccountsStatusLabel()); err != nil {
		t.Fatalf("open Accounts popover: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.AccountsSwitch() + " Personal"); err != nil {
		t.Fatalf("switch to Personal account: %v", err)
	}
	tt.Frame()
	act, ok := accts.ActiveFor(agent.Claude)
	if !ok || act.Name != "Personal" {
		t.Fatalf("active account = %+v, want Personal", act)
	}
}
