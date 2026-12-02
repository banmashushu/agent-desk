package view

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// sendSlash sends text from session id's composer.
func sendSlash(t *testing.T, m *Model, id, text string) {
	t.Helper()
	*m.draft(id) = text
	if err := m.sendFrom(id); err != nil {
		t.Fatalf("sending %q: %v", text, err)
	}
}

func TestSlashCommandsHandTasksOn(t *testing.T) {
	spec := filepath.Join(t.TempDir(), "spec.md")
	core := newFakeCore()
	m := NewModel(core)
	sendSlash(t, m, "s-claude", "/codex  write the tests ")
	m.attach("s-claude", []string{spec})
	sendSlash(t, m, "s-claude", "/BOTH\ncompare parsers")
	if len(core.handed) != 2 || core.handed[0].task != "write the tests" || len(core.handed[0].providers) != 1 || core.handed[0].providers[0] != agent.Codex {
		t.Fatalf("handed = %+v", core.handed)
	}
	if len(core.handed[1].providers) != 2 || core.handed[1].task != agent.WithFiles("compare parsers", []string{spec}) || len(m.attached["s-claude"]) != 0 {
		t.Fatalf("handed = %+v", core.handed)
	}
	if len(core.sent) != 0 || *m.draft("s-claude") != "" {
		t.Fatalf("sent %+v, draft %q", core.sent, *m.draft("s-claude"))
	}
}

func TestASlashCommandWithoutItsArgumentKeepsTheDraft(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	sendSlash(t, m, "s-claude", "/claude")
	sendSlash(t, m, "s-claude", "/rename  ")
	if len(core.handed) != 0 || len(core.sent) != 0 || *m.draft("s-claude") != "/rename  " {
		t.Fatalf("handed %+v, sent %+v, draft %q", core.handed, core.sent, *m.draft("s-claude"))
	}
	if len(m.toasts) != 2 || m.toasts[1].Title != locales.SlashNeedsArg("/rename <"+locales.SlashArgTitle()+">") {
		t.Fatalf("toasts = %+v", m.toasts)
	}
}

func TestEnterKeepsACommandShortOfItsArgument(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	typeInComposer(t, tt, "/rename")
	tt.Key(0, ui.KeyEnter)
	tt.Advance(time.Second)
	if *m.draft("s-claude") != "/rename" || len(core.sent) != 0 {
		t.Fatalf("draft %q, sent %+v", *m.draft("s-claude"), core.sent)
	}
	tt.Type(" Parser work")
	tt.Key(0, ui.KeyEnter)
	tt.Advance(time.Second)
	if s, _ := m.session("s-claude"); s.Title != "Parser work" || *m.draft("s-claude") != "" {
		t.Fatalf("title %q, draft %q", s.Title, *m.draft("s-claude"))
	}
}

func TestSlashCommandsSwitchPermissionEffortAndTitle(t *testing.T) {
	core := newFakeCore()
	core.models = map[agent.Provider][]agent.Model{agent.Claude: {{ID: "opus", Efforts: []string{"low", "high"}, IsDefault: true}}}
	m := NewModel(core)
	sendSlash(t, m, "s-claude", "/auto")
	sendSlash(t, m, "s-claude", "/plan")
	sendSlash(t, m, "s-claude", "/effort High")
	sendSlash(t, m, "s-claude", "/effort")
	sendSlash(t, m, "s-claude", "/rename Login refactor")
	s, _ := m.session("s-claude")
	if !s.PlanMode || s.Permission != agent.PermissionAuto || s.Title != "Login refactor" {
		t.Fatalf("session = %+v", s)
	}
	sets := core.ctl.modelSets
	if len(sets) != 2 || sets[0].effort != "high" || sets[1].effort != "" {
		t.Fatalf("model sets = %+v", sets)
	}
	m.toasts = nil
	sendSlash(t, m, "s-claude", "/effort turbo")
	if len(core.ctl.modelSets) != 2 || len(m.toasts) != 1 || m.toasts[0].Title != locales.SlashUnknownLevel("turbo") {
		t.Fatalf("an unknown effort was taken: %+v, %+v", core.ctl.modelSets, m.toasts)
	}
}

func TestSlashPlanWorksForCodexForwardsTaskAndPreservesAuto(t *testing.T) {
	spec := filepath.Join(t.TempDir(), "spec.md")
	core := newFakeCore()
	m := NewModel(core)
	sendSlash(t, m, "s-codex", "/auto")
	m.attach("s-codex", []string{spec})
	sendSlash(t, m, "s-codex", "/plan Refactor checkout flow")
	s, _ := m.session("s-codex")
	if !s.PlanMode || s.Permission != agent.PermissionAuto {
		t.Fatalf("expected Codex PlanMode=true with PermissionAuto preserved, got %+v", s)
	}
	if len(core.sent) != 1 || core.sent[0].sessionID != "s-codex" || core.sent[0].text != "Refactor checkout flow" || len(core.sent[0].files) != 1 {
		t.Fatalf("expected /plan task forwarded with attachment, got %+v", core.sent)
	}
	sendSlash(t, m, "s-codex", "/plan off")
	s, _ = m.session("s-codex")
	if s.PlanMode || s.Permission != agent.PermissionAuto {
		t.Fatalf("expected /plan off to exit PlanMode while keeping Auto, got %+v", s)
	}
}

func TestSlashStopAndArchive(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	sendSlash(t, m, "s-claude", "/stop")
	sendSlash(t, m, "s-codex", "/stop")
	if len(core.ctl.interrupts) != 1 || core.ctl.interrupts[0] != "s-codex" {
		t.Fatalf("interrupts = %v", core.ctl.interrupts)
	}
	sendSlash(t, m, "s-claude", "/archive")
	if _, ok := m.session("s-claude"); ok || len(core.ArchivedSessions()) != 1 {
		t.Fatal("the session was not archived")
	}
}

func TestUnknownSlashCommandsGoToTheAgent(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	sendSlash(t, m, "s-claude", "/review the diff")
	sendSlash(t, m, "s-codex", "/custom-cmd")
	sendSlash(t, m, "s-claude", "plain /codex text")
	if len(core.sent) != 3 || core.sent[0].text != "/review the diff" || core.sent[1].text != "/custom-cmd" {
		t.Fatalf("sent = %+v", core.sent)
	}
}

func TestAFailedSlashCommandSaysSo(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	core.ctl.failWith = errors.New("agent: /secret/path refused")
	sendSlash(t, m, "s-claude", "/auto")
	sendSlash(t, m, "s-codex", "/stop")
	sendSlash(t, m, "s-claude", "/rename X")
	want := []string{locales.PermissionFailed(), locales.SlashStopFailed(), locales.RenameFailed()}
	if len(m.toasts) != len(want) {
		t.Fatalf("toasts = %+v", m.toasts)
	}
	for i, w := range want {
		if m.toasts[i].Title != w || m.toasts[i].Description != "" {
			t.Errorf("toast %d = %+v, want %q", i, m.toasts[i], w)
		}
	}
}

func TestTypingASlashShowsTheCommandsThatFit(t *testing.T) {
	m := NewModel(newFakeCore())
	tt := newTester(t, m)
	typeInComposer(t, tt, "/")
	tt.Advance(time.Second)
	for _, want := range []string{"/codex <" + locales.SlashArgTask() + ">", "/plan", "/auto", locales.SlashStop()} {
		if !tt.HasText(want) {
			t.Errorf("missing hint %q", want)
		}
	}
	tt.Type("pl")
	tt.Advance(time.Second)
	if tt.HasText("/codex <"+locales.SlashArgTask()+">") || !tt.HasText("/plan") {
		t.Fatalf("hints for /pl: %q", tt.Texts())
	}
	if err := tt.Click("/plan"); err != nil {
		t.Fatal(err)
	}
	if *m.draft("s-claude") != "/plan " {
		t.Fatalf("draft = %q", *m.draft("s-claude"))
	}
	tt.Advance(time.Second)
	if tt.HasText(locales.SlashPlanDesc()) {
		t.Fatal("the hints stay once the command is typed")
	}
}
