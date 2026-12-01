package view

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

func templatesRig(t *testing.T) *settingsRig {
	t.Helper()
	r := newSettingsRig(t)
	ts, err := config.OpenTemplates(filepath.Join(t.TempDir(), "templates.json"))
	if err != nil {
		t.Fatal(err)
	}
	r.m.settings.hooks.Templates = ts
	return r
}

func TestAWorkflowSendsTheTaskInItsTemplate(t *testing.T) {
	r := templatesRig(t)
	tt := newTester(t, r.m)
	typeInComposer(t, tt, "add a cache")
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.WorkflowCompare()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	sent := r.core.sentMessages()
	if len(sent) != 1 || sent[0].text != locales.WorkflowCompareText("add a cache") || !strings.Contains(sent[0].text, "create_agent") {
		t.Fatalf("sent = %+v", sent)
	}
	if *r.m.draft("s-claude") != "" {
		t.Fatal("the draft stays after the workflow went")
	}
}

func TestTheUsersTemplatesAreAddedUsedAndDeleted(t *testing.T) {
	r := templatesRig(t)
	tt := openSettingsPage(t, r)
	if !tt.HasText(locales.WorkflowsEmpty()) || !tt.HasText(locales.WorkflowSplit()) {
		t.Fatalf("texts %q", tt.Texts())
	}
	r.m.settings.newTemplate = config.Template{Name: "Security pass", Text: "Check {task} for injection"}
	if err := tt.Click(locales.WorkflowAdd()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := r.m.settings.hooks.Templates.List(); len(got) != 1 || got[0].Name != "Security pass" || r.m.settings.newTemplate.Name != "" {
		t.Fatalf("templates = %+v, form %+v", got, r.m.settings.newTemplate)
	}
	ws := r.m.workflows()
	if last := ws[len(ws)-1]; last.name != "Security pass" || last.fill("login") != "Check login for injection" {
		t.Fatalf("the template is not offered: %+v", last.name)
	}
	if err := tt.Click(locales.WorkflowAdd()); err != nil { // the form is empty now
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText(locales.WorkflowSaveFailed()) {
		t.Fatalf("an empty template is not refused aloud: %q", tt.Texts())
	}
	clickLastNamed(t, tt, locales.WorkflowDelete()+" Security pass 0")
	if len(r.m.settings.hooks.Templates.List()) != 0 {
		t.Fatal("the template was not deleted")
	}
}

func TestAWorkflowNeedsATask(t *testing.T) {
	r := templatesRig(t)
	tt := newTester(t, r.m)
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	_ = tt.Click(locales.WorkflowCompare())
	tt.Frame()
	if len(r.core.sentMessages()) != 0 {
		t.Fatal("the workflow ran without a task")
	}
	if len(NewModel(newFakeCore()).workflows()) != 4 {
		t.Fatal("without settings only the built-in workflows show")
	}
}
