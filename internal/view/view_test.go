package view

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func newTester(t *testing.T, m *Model) *ui.Tester {
	t.Helper()
	return ui.NewTester(m.Root, 1280, 820)
}

func typeInComposer(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type(text)
}

func TestRootShowsSessionsAndSelectedTranscript(t *testing.T) {
	tt := newTester(t, NewModel(newFakeCore()))

	for _, want := range []string{"Claude task", "Codex task", "Refactor the login flow", "go test ./...", "Refactored and tested."} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
	if tt.HasText("Fix the CSV export") {
		t.Error("shows a message of a session that is not selected")
	}
}

func TestClickingASessionShowsIt(t *testing.T) {
	m := NewModel(newFakeCore())
	tt := newTester(t, m)

	if err := tt.Click("Codex task"); err != nil {
		t.Fatal(err)
	}

	if s, _ := m.Selected(); s.ID != "s-codex" {
		t.Fatalf("selected = %q", s.ID)
	}
	// The live reply fades in word by word; let it finish.
	tt.Advance(2 * time.Second)
	if !tt.HasText("Fix the CSV export") || !tt.HasText("Looking at the export code") {
		t.Errorf("codex transcript missing in %q", tt.Texts())
	}
}

func TestEnterSendsTheDraft(t *testing.T) {
	core := newFakeCore()
	tt := newTester(t, NewModel(core))

	typeInComposer(t, tt, "write a test")
	tt.Key(0, ui.KeyEnter)

	got := core.sentMessages()
	if len(got) != 1 || got[0].text != "write a test" {
		t.Fatalf("sent = %+v", got)
	}
	if !tt.HasText("write a test") {
		t.Errorf("sent message not shown in %q", tt.Texts())
	}
}

func TestShiftEnterAndBlankEnterDoNotSend(t *testing.T) {
	core := newFakeCore()
	tt := newTester(t, NewModel(core))

	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Type("first line")
	tt.Key(ui.Shift, ui.KeyEnter)

	if got := core.sentMessages(); len(got) != 0 {
		t.Fatalf("sent = %+v, want nothing", got)
	}
}

func TestSendButtonSends(t *testing.T) {
	core := newFakeCore()
	tt := newTester(t, NewModel(core))

	typeInComposer(t, tt, "via button")
	if err := tt.Click(locales.ComposerSend()); err != nil {
		t.Fatal(err)
	}

	if got := core.sentMessages(); len(got) != 1 || got[0].text != "via button" {
		t.Fatalf("sent = %+v", got)
	}
}

func TestDraftStaysWithItsSession(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	typeInComposer(t, tt, "for claude")
	if err := tt.Click("Codex task"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)

	if got := core.sentMessages(); len(got) != 0 {
		t.Fatalf("claude's draft was sent: %+v", got)
	}
	if *m.draft("s-claude") != "for claude" {
		t.Errorf("claude draft = %q", *m.draft("s-claude"))
	}
}

func TestFailedSendShowsLocalizedToastAndKeepsDraft(t *testing.T) {
	core := newFakeCore()
	core.err = errors.New("pipe closed: token=secret42")
	m := NewModel(core)
	tt := newTester(t, m)

	typeInComposer(t, tt, "will fail")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	if !tt.HasText(locales.ComposerSendFailed()) || !tt.HasText(locales.ComposerSendFailedDetail()) {
		t.Errorf("no toast in %q", tt.Texts())
	}
	for _, text := range tt.Texts() {
		if text == "pipe closed: token=secret42" {
			t.Error("raw error shown to the user")
		}
	}
	if *m.draft("s-claude") != "will fail" {
		t.Errorf("draft = %q, want kept", *m.draft("s-claude"))
	}
}

func TestNoteAndFailedToolItems(t *testing.T) {
	core := newFakeCore()
	s := core.Sessions()[0].
		WithItem(agent.Item{ID: "n1", Kind: agent.ItemNote, Text: "child task finished"}).
		WithItem(agent.Item{ID: "t1", Kind: agent.ItemTool, Title: "make build", Failed: true})
	core.replace([]agent.Snapshot{s})
	tt := newTester(t, NewModel(core))

	for _, want := range []string{"child task finished", locales.NoteLabel(), "make build", locales.ToolFailed()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}

func TestLiveItemWithUnusualIDRenders(t *testing.T) {
	core := newFakeCore()
	live := agent.Item{ID: "live", Kind: agent.ItemAgent, Text: "streaming"}
	s := core.Sessions()[0].WithItem(agent.Item{ID: "0", Kind: agent.ItemAgent, Text: "zero"})
	s.Live = &live
	core.replace([]agent.Snapshot{s})
	tt := newTester(t, NewModel(core))
	tt.Advance(2 * time.Second)

	if !tt.HasText("streaming") || !tt.HasText("zero") {
		t.Errorf("missing items in %q", tt.Texts())
	}
}

func TestToggleSidebarAndPanel(t *testing.T) {
	m := NewModel(newFakeCore())
	tt := newTester(t, m)

	if err := tt.Click(locales.TitleBarToggleSidebar()); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.TitleBarTogglePanel()); err != nil {
		t.Fatal(err)
	}
	if m.sidebarOpen || m.panelOpen {
		t.Fatalf("sidebarOpen=%v panelOpen=%v, want both closed", m.sidebarOpen, m.panelOpen)
	}
}

func TestPanelShowsQuotaPlaceholder(t *testing.T) {
	tt := newTester(t, NewModel(newFakeCore()))
	if !tt.HasText(locales.PanelQuota()) || !tt.HasText(locales.PanelQuotaPending()) {
		t.Errorf("quota panel missing in %q", tt.Texts())
	}
}

func TestEmptyStateWithoutSessions(t *testing.T) {
	tt := newTester(t, NewModel(&fakeCore{}))
	if !tt.HasText(locales.ChatEmpty()) {
		t.Errorf("empty state missing in %q", tt.Texts())
	}
}
