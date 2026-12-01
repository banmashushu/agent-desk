package view

import (
	"context"
	"path/filepath"
	"testing"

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
}
