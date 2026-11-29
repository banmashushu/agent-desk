package view

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestTheOverviewShowsTreesAtWork(t *testing.T) {
	core := parentCore() // the Claude session with two agents at work
	core.replace(append(core.Sessions(),
		agent.Snapshot{ID: "quiet", Title: "Quiet tree", Provider: agent.Codex, Status: agent.StatusDone},
		agent.Snapshot{ID: "quiet-kid", ParentID: "quiet", Title: "Old agent", Provider: agent.Codex, Status: agent.StatusDone, Branch: "agent-desk/old"},
	))
	m := NewModel(core)
	tt := ui.NewTester(m.Root, 1280, 900)
	if err := tt.Click(locales.OverviewTitle()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{locales.OverviewRunning("2"), locales.OverviewWaiting("1"), "Write parser tests", "Update docs", locales.ChildWaiting("1")} {
		if !tt.HasText(want) {
			t.Errorf("missing %q", want)
		}
	}
	if hasAccess(tt, locales.ChildOpen()+" Old agent") {
		t.Fatal("a tree at rest shows while only trees at work should")
	}
	if err := tt.Click(locales.OverviewActiveOnly()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !hasAccess(tt, locales.ChildOpen()+" Old agent") || !tt.HasText("agent-desk/old") {
		t.Fatal("all trees do not show once asked")
	}
	if err := tt.Click(locales.ChildOpen() + " Update docs"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.selected != "kid-2" || m.overviewOpen {
		t.Fatalf("selected %q, overview %v", m.selected, m.overviewOpen)
	}
}

func TestAnEmptyOverviewSaysWhatToDo(t *testing.T) {
	m := NewModel(newFakeCore())
	m.OpenOverview()
	tt := newTester(t, m)
	if !tt.HasText(locales.OverviewEmpty()) {
		t.Fatalf("texts %q", tt.Texts())
	}
	m.overviewAll = true
	tt.Frame()
	if !tt.HasText(locales.OverviewEmptyAll()) {
		t.Fatalf("texts %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if m.overviewOpen {
		t.Fatal("Escape closes the overview")
	}
	items := m.Menu(MenuHooks{Do: func(fn func()) { fn() }})
	choose(t, items, locales.MenuOverview())
	if !m.overviewOpen {
		t.Fatal("the menu opens the overview")
	}
}

func TestOnePageAtATime(t *testing.T) {
	r := newSettingsRig(t)
	r.m.OpenOverview()
	r.m.OpenSettings()
	if r.m.overviewOpen || !r.m.settingsOpen {
		t.Fatal("two pages at once")
	}
	r.m.OpenOverview()
	if r.m.settingsOpen || !r.m.pageOpen() {
		t.Fatal("the overview did not replace the settings")
	}
	r.m.showSession()
	if r.m.pageOpen() {
		t.Fatal("a page stayed")
	}
}
