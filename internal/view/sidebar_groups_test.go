package view

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestTheSidebarGroupsSessionsByProject(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{ID: "a1", Title: "Fix login", Cwd: "/src/shop", Provider: agent.Codex},
		{ID: "b1", Title: "Docs", Cwd: "/src/blog", Provider: agent.Claude},
		{ID: "a2", ParentID: "a1", Title: "Tests", Cwd: "/home/.agent-desk/worktrees/shop-1", Repo: "/src/shop", Provider: agent.Codex},
		{ID: "a3", Title: "Refactor", Cwd: "/home/.agent-desk/worktrees/shop-2/pkg", Repo: "/src/shop", Provider: agent.Claude},
	})
	m := NewModel(core)
	var got []string
	for _, it := range m.sidebarItems() {
		if it.row.ID == "" {
			got = append(got, "#"+it.project)
		} else {
			got = append(got, it.row.ID)
		}
	}
	want := []string{"#/src/shop", "a1", "a2", "a3", "#/src/blog", "b1"}
	if len(got) != len(want) {
		t.Fatalf("items = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("items = %v, want %v", got, want)
		}
	}
	tt := newTester(t, m)
	if !tt.HasText("shop") || !tt.HasText("blog") {
		t.Fatal("no project headings")
	}
	m.Select("a3")
	m.SelectAdjacent(1)
	if m.selected != "b1" {
		t.Fatalf("after the last of a project comes the next project's first, as shown: %q", m.selected)
	}
	single := NewModel(newFakeCore())
	var singleHeadings int
	for _, it := range single.sidebarItems() {
		if it.row.ID == "" {
			singleHeadings++
		}
	}
	if singleHeadings != 1 {
		t.Fatalf("single project headings = %d, want 1", singleHeadings)
	}
}

func TestTheHeaderOpensTheSessionsFolder(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/src/shop"
	core.replace(sessions)
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	var revealed, opened []string
	m.reveal = func(p string) { revealed = append(revealed, p) }
	m.openTerminal = func(p string) error { opened = append(opened, p); return errors.New("no terminal") }
	tt := newTester(t, m)
	if err := tt.Click(locales.RevealFolder()); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.OpenTerminal()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(revealed) != 1 || revealed[0] != "/src/shop" || len(opened) != 1 || opened[0] != "/src/shop" {
		t.Fatalf("revealed %v, opened %v", revealed, opened)
	}
	tt.Frame()
	if !tt.HasText(locales.OpenTerminalFailed()) {
		t.Fatalf("a failed terminal is not said: %q", tt.Texts())
	}
	if err := terminalAt("-a"); err == nil {
		t.Fatal("a folder that reads as a flag went to open")
	}
}

func TestFindStepsThroughTheTranscript(t *testing.T) {
	if got := findItems([]agent.Item{{Text: "Run the TESTS"}, {Title: "go test ./..."}, {Text: "nothing"}}, " test "); len(got) != 2 || got[1] != 1 {
		t.Fatalf("matches = %v", got)
	}
	if findItems([]agent.Item{{Text: "x"}}, "  ") != nil {
		t.Fatal("an empty query matched")
	}
	m := NewModel(newFakeCore())
	items := m.Menu(MenuHooks{Do: func(fn func()) { fn() }})
	choose(t, items, locales.MenuFind())
	if !m.findOpen {
		t.Fatal("the menu opens no find bar")
	}
	tt := newTester(t, m)
	tt.Type("tested")
	tt.Frame()
	if m.findQuery != "tested" || m.foundQuery != "tested" {
		t.Fatalf("query %q, found %q", m.findQuery, m.foundQuery)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(time.Second)
	if m.findOpen {
		t.Fatal("Escape keeps the find bar")
	}
}
