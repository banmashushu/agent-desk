package view

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestFileMentionAutocompleteWithKeyboard(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = "/repo"
	core.replace(sessions)

	m := NewModel(core)
	m.listFiles = func(string) []string {
		return []string{"README.md", "internal/view/chat.go", "internal/view/composer.go", "main.go"}
	}
	tt := newTester(t, m)

	typeInComposer(t, tt, "check @comp")
	tt.Advance(time.Second)
	if !tt.HasText("composer.go") {
		t.Fatalf("expected composer.go completion; texts = %q", tt.Texts())
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := *m.draft("s-claude"); got != "check @internal/view/composer.go " {
		t.Fatalf("draft after Tab = %q", got)
	}

	// Opening the + menu and clicking @ Mention file inserts '@' and opens file completions.
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.ComposerMentionFile()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := *m.draft("s-claude"); got != "check @internal/view/composer.go @" {
		t.Fatalf("draft after @ button = %q", got)
	}
	// Down arrow moves selection, Enter accepts it without sending. The
	// agents to hand the message to come first (Codex, Claude, all, auto), so
	// the second file is five steps down.
	for range 5 {
		tt.Key(0, ui.KeyDown)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(core.sentMessages()) != 0 || *m.draft("s-claude") != "check @internal/view/composer.go @internal/view/chat.go " {
		t.Fatalf("draft=%q sent=%v", *m.draft("s-claude"), core.sentMessages())
	}
	if tg := m.composerTargets["s-claude"]; len(tg.agents) != 0 {
		t.Fatalf("picking a file tagged agents: %+v", tg)
	}
}

func TestSkillAutocompleteAndCompactAndContextBadge(t *testing.T) {
	core := newFakeCore()
	core.skills = map[agent.Provider][]agent.Skill{
		agent.Claude: {
			{Name: "mygo-maintenance", Description: "Maintain MyGo apps", Source: "project"},
		},
		agent.Codex: {
			{Name: "mygo-maintenance", Description: "Maintain MyGo apps", Path: "/repo/.agents/skills/mygo-maintenance/SKILL.md", Source: "project"},
		},
	}
	sessions := core.Sessions()
	sessions[0].Usage = agent.Usage{Input: 10000, Output: 500, ContextUsed: 80000, ContextWindow: 200000}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)
	wantCtx := locales.ContextDetail("40", "80k", "200k")
	if !tt.HasText(wantCtx) {
		t.Fatalf("expected context meter %q; texts = %q", wantCtx, tt.Texts())
	}
	// Clicking the context ring is read-only and must NOT trigger compact.
	_ = tt.Click(wantCtx)
	tt.Frame()
	if len(core.control().compacts) != 0 {
		t.Fatalf("clicking context ring unexpectedly triggered compact: %v", core.control().compacts)
	}

	// Typing '$' shows skills; Tab accepts. For Claude at start of message, inserts '/mygo-maintenance '.
	typeInComposer(t, tt, "$mygo")
	tt.Advance(time.Second)
	if !tt.HasText("$mygo-maintenance") {
		t.Fatalf("missing skill completion; texts = %q", tt.Texts())
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := *m.draft("s-claude"); got != "/mygo-maintenance " {
		t.Fatalf("Claude skill completion = %q", got)
	}

	// /compact invokes core.Compact.
	sendSlash(t, m, "s-claude", "/compact")
	if !slices.Equal(core.control().compacts, []string{"s-claude"}) {
		t.Fatalf("compacts = %v", core.control().compacts)
	}
}

func TestPromptHistoryAndChangesMentionAndSidebarGroups(t *testing.T) {
	core := newFakeCore()
	core.replace([]agent.Snapshot{
		{
			ID: "a1", Title: "Fix login", Cwd: "/src/shop", Provider: agent.Claude, Status: agent.StatusDone,
			Items: []agent.Item{
				{ID: "u1", Kind: agent.ItemUser, Text: "first prompt"},
				{ID: "u2", Kind: agent.ItemUser, Text: "second prompt"},
			},
		},
		{ID: "b1", Title: "Docs", Cwd: "/src/blog", Provider: agent.Codex, Status: agent.StatusIdle},
	})
	core.changes = map[string]changes.Result{
		"a1": {State: changes.Ready, Changes: gitx.Changes{Files: []gitx.FileChange{{Path: "auth/login.go", Status: "modified", Added: 5}}}},
	}
	m := NewModel(core)
	tt := newTester(t, m)

	// Up/Down steps through user prompt history.
	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if *m.draft("a1") != "second prompt" {
		t.Fatalf("first Up = %q", *m.draft("a1"))
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if *m.draft("a1") != "first prompt" {
		t.Fatalf("second Up = %q", *m.draft("a1"))
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if *m.draft("a1") != "" {
		t.Fatalf("Down back to empty = %q", *m.draft("a1"))
	}

	// Clicking @ on a changed file in Changes panel quotes it in the composer.
	if err := tt.Click(locales.ChangesMention("auth/login.go")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if *m.draft("a1") != "@auth/login.go " {
		t.Fatalf("draft after changes mention = %q", *m.draft("a1"))
	}

	// Collapsing a project group hides its sessions; clicking + opens New Session pre-filled with that project.
	if err := tt.Click("blog"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Docs") {
		t.Fatal("collapsed project group still shows its session")
	}
	if err := tt.Click(locales.SidebarNewInProject("blog")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !m.newSession.open || filepath.ToSlash(m.newSession.cwd) != "/src/blog" {
		t.Fatalf("newSession = %+v", m.newSession)
	}
}
