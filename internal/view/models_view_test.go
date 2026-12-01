package view

import (
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func modelCore() *fakeCore {
	core := newFakeCore()
	core.models = map[agent.Provider][]agent.Model{
		agent.Codex:  {{ID: "gpt-sol", Name: "GPT Sol", Efforts: []string{"low", "high"}}, {ID: "gpt-luna", Name: "GPT Luna"}},
		agent.Claude: {{ID: "opus", Name: "Opus"}, {ID: "sonnet", Name: "Sonnet"}},
	}
	return core
}

func TestTheNewSessionDialogOffersTheAgentsModels(t *testing.T) {
	core := modelCore()
	m := NewModel(core)
	m.home = t.TempDir()
	m.openNewSession()
	tt := newTester(t, m)
	tt.Frame()
	if !tt.HasText(locales.ModelLabel()) || !tt.HasText(locales.ModelDefault()) {
		t.Fatalf("dialog = %q", tt.Texts())
	}
	m.newSession.model = "gpt-sol"
	if !m.createSession() {
		t.Fatalf("problem = %q", m.newSession.problem)
	}
	if got := core.control().created; got[0] != (created{agent.Codex, m.home, "gpt-sol"}) {
		t.Fatalf("created = %+v", got)
	}
}

func TestSwitchingAgentsClearsAModelOfTheOther(t *testing.T) {
	m := NewModel(modelCore())
	m.openNewSession()
	m.newSession.model = "gpt-sol"
	m.newSession.provider = 1 // Claude
	m.fitModelChoice()
	if m.newSession.model != "" {
		t.Fatalf("model = %q", m.newSession.model)
	}
	m.newSession.model = "sonnet"
	m.fitModelChoice()
	if m.newSession.model != "sonnet" {
		t.Fatal("a model of the chosen agent stays")
	}
}

func TestTheComposerSwitchesModelAndEffort(t *testing.T) {
	core := modelCore()
	sessions := core.Sessions()
	sessions[1].ModelChoice = "gpt-sol"
	core.replace(sessions)
	m := NewModel(core)
	m.Select("s-codex")
	tt := newTester(t, m)
	if !tt.HasText("GPT Sol") {
		t.Fatalf("composer = %q", tt.Texts())
	}
	if err := tt.Click(locales.ComposerSessionSettings()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.EffortDefault()) {
		t.Fatalf("settings popover = %q", tt.Texts())
	}
	s, _ := m.Selected()
	m.chooseModel(s, "gpt-luna")
	m.chooseEffort(s, "high")
	got := core.control().modelSets
	if len(got) != 2 || got[0] != (modelSet{"s-codex", "gpt-luna", ""}) || got[1] != (modelSet{"s-codex", "gpt-sol", "high"}) {
		t.Fatalf("model sets = %+v", got)
	}
}

func TestEffortsFollowTheReportedModelWhenTheDefaultIsChosen(t *testing.T) {
	models := []agent.Model{{ID: "gpt-sol", Efforts: []string{"low"}}}
	if got := effortsFor(models, agent.Snapshot{Model: "gpt-sol"}); len(got) != 1 {
		t.Fatalf("efforts = %v", got)
	}
	if got := effortsFor(models, agent.Snapshot{ModelChoice: "other", Model: "gpt-sol"}); got != nil {
		t.Fatalf("efforts = %v", got)
	}
	opts := modelOptions(models, "unlisted")
	if len(opts) != 3 || opts[0].Label != locales.ModelDefault() || opts[2].Value != "unlisted" {
		t.Fatalf("options = %+v", opts)
	}
}

func TestStopsByAgentDeskAreNoted(t *testing.T) {
	_, text, _ := noteWords(agent.Item{Kind: agent.ItemNote, Code: agent.NoteOutOfTime, Text: "2"})
	if text != locales.NoteOutOfTime("2") || !strings.Contains(text, "2") {
		t.Fatalf("out of time = %q", text)
	}
	if _, text, _ := noteWords(agent.Item{Kind: agent.ItemNote, Code: agent.NoteCancelled}); text != locales.NoteCancelled() {
		t.Fatalf("cancelled = %q", text)
	}
}

func TestAFailedModelSwitchIsNoted(t *testing.T) {
	label, text, _ := noteWords(agent.Item{Kind: agent.ItemNote, Code: agent.NoteModelFailed})
	if label != locales.NoteLabel() || text != locales.NoteModelFailed() {
		t.Fatalf("note = %q %q", label, text)
	}
}

func TestAClaudeSessionOnItsDefaultModelOffersEfforts(t *testing.T) {
	models := []agent.Model{
		{ID: "opus", Runs: "claude-opus-5-5", IsDefault: true, Efforts: []string{"low", "max"}},
		{ID: "haiku", Runs: "claude-haiku-5-5"},
	}
	if got := effortsFor(models, agent.Snapshot{}); len(got) != 2 {
		t.Fatalf("before it runs, the default's efforts: %v", got)
	}
	if got := effortsFor(models, agent.Snapshot{Model: "claude-haiku-5-5"}); len(got) != 0 {
		t.Fatalf("running haiku, which has none: %v", got)
	}
	if got := effortsFor(models, agent.Snapshot{ModelChoice: "opus"}); len(got) != 2 {
		t.Fatalf("opus chosen: %v", got)
	}
	core := newFakeCore()
	core.models = map[agent.Provider][]agent.Model{agent.Claude: models}
	tt := newTester(t, NewModel(core)) // the Claude session, on its default
	if err := tt.Click(locales.ComposerSessionSettings()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.EffortLabel()) || !tt.HasText("max") {
		t.Fatalf("no effort controls in settings popover: %q", tt.Texts())
	}
}

func TestCodexComposerTogglesFastModeServiceTier(t *testing.T) {
	core := modelCore()
	m := NewModel(core)
	m.Select("s-codex")
	tt := newTester(t, m)

	// Toggle Fast Mode ON via the pill ⚡ button.
	if err := tt.Click(locales.ComposerFastMode()); err != nil {
		t.Fatalf("click fast toggle on: %v", err)
	}
	tt.Frame()
	if s, _ := m.Selected(); !isFastServiceTier(s.ServiceTier) {
		t.Fatalf("expected fast serviceTier after toggle on, got %q", s.ServiceTier)
	}

	// Toggle Fast Mode OFF -> explicitly sets "default".
	if err := tt.Click(locales.ComposerFastMode()); err != nil {
		t.Fatalf("click fast toggle off: %v", err)
	}
	tt.Frame()
	if s, _ := m.Selected(); s.ServiceTier != "default" {
		t.Fatalf("expected serviceTier='default' after toggle off, got %q", s.ServiceTier)
	}
}
