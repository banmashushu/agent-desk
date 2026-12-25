package view

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/daemon"
	"agent-desk/internal/gitx"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

func TestM1StatusBarShowsQuotaAndWorkspaceToggles(t *testing.T) {
	core := newFakeCore()
	core.quotas = []quota.Snapshot{
		{
			Provider:  agent.Codex,
			Available: true,
			Windows:   []quota.Window{{Kind: quota.FiveHour, UsedPercent: 42}},
		},
		{
			Provider:  agent.Claude,
			Available: true,
			Windows:   []quota.Window{{Kind: quota.Weekly, UsedPercent: 91}},
		},
	}
	m := NewModel(core)
	m.now = func() time.Time { return quotaNow }
	tt := newTester(t, m)

	for _, want := range []string{
		locales.PanelQuota(),
		locales.QuotaHighest("Codex", "42"),
		locales.QuotaHighest("Claude", "91"),
		locales.StatusBarTerminal(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("status bar missing %q in %q", want, strings.Join(tt.Texts(), " | "))
		}
	}

	if m.termOpen {
		t.Fatal("terminal should start closed")
	}
	if err := tt.Click(locales.StatusBarTerminal()); err != nil {
		t.Fatalf("click terminal toggle: %v", err)
	}
	if !m.termOpen {
		t.Fatal("clicking status bar terminal pill did not toggle terminal drawer")
	}
}

func TestM1AtCompletionCategoryTabsQuotaBadgeAndSessionCitation(t *testing.T) {
	core := newFakeCore()
	core.quotas = []quota.Snapshot{
		{
			Provider:  agent.Claude,
			Available: true,
			Windows:   []quota.Window{{Kind: quota.FiveHour, UsedPercent: 18}},
		},
	}
	m := NewModel(core)
	m.listFiles = func(string) []string { return []string{"cmd/main.go", "internal/view/root.go"} }
	s, ok := m.Selected()
	if !ok {
		t.Fatal("no selected session")
	}
	tt := newTester(t, m)
	typeInComposer(t, tt, "@")
	tt.Frame()

	// Category tabs, live inline quota badge, and footer shortcut hint should render.
	for _, want := range []string{
		locales.CompleteTabAll(),
		locales.CompleteTabAgents(),
		locales.CompleteTabFiles(),
		locales.CompleteTabSessions(),
		"5h 18%",
		locales.CompleteFooterHint(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("@ popup missing %q in %q", want, strings.Join(tt.Texts(), " | "))
		}
	}

	// Switch to Sessions tab via click and verify another session appears and cites cleanly.
	if err := tt.Click(locales.CompleteTabSessions() + " 1"); err != nil {
		t.Fatalf("click Sessions tab: %v", err)
	}
	if m.completeTab != completeTabSessions {
		t.Fatalf("completeTab = %d, want %d", m.completeTab, completeTabSessions)
	}
	ac, open := m.activeCompletion(s, "@")
	if !open || len(ac.items) == 0 {
		t.Fatalf("expected session completions on Sessions tab, got open=%v items=%d", open, len(ac.items))
	}
	if !strings.HasPrefix(ac.items[0].insert, "[Ref: ") {
		t.Fatalf("unexpected session citation insert: %q", ac.items[0].insert)
	}

	// Keyboard Right cycles from Sessions back to All when query is empty.
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if m.completeTab != completeTabAll {
		t.Fatalf("completeTab after Right = %d, want %d", m.completeTab, completeTabAll)
	}
}

func TestM1RightPanelBranchAndTasksTabs(t *testing.T) {
	core := backgroundCore()
	sessions := core.Sessions()
	for i := range sessions {
		if sessions[i].ID == "s-claude" {
			sessions[i].Cwd = "/repo"
		}
	}
	core.replace(sessions)
	core.gitTree = gitx.GitTree{
		Branch: "feat/antumi-ui",
		Branches: []gitx.BranchInfo{
			{Name: "feat/antumi-ui", Current: true, Ahead: 2},
			{Name: "main", Behind: 1},
		},
		Graph: []gitx.GraphRow{
			{Graph: "* ", Hash: "abc1234", Refs: []string{"HEAD -> feat/antumi-ui"}, Subject: "Add status bar", RelDate: "2m ago"},
		},
	}
	m := NewModel(core)
	m.Select("s-claude")
	tt := newTester(t, m)

	// Switch to Branch tab via More overflow menu and verify embedded commit graph renders.
	if err := tt.Click(locales.PanelTabMore()); err != nil {
		t.Fatalf("click More tools menu: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.PanelTabBranch()); err != nil {
		t.Fatalf("click Branch tab: %v", err)
	}
	for _, want := range []string{"feat/antumi-ui", "abc1234", "Add status bar", locales.PanelBranchFullGraph()} {
		if !tt.HasText(want) {
			t.Fatalf("Branch tab missing %q in %q", want, strings.Join(tt.Texts(), " | "))
		}
	}

	// Switch to Tasks tab and verify delegated sub-agent card renders in the right inspector.
	if err := tt.Click(locales.PanelTabTasks() + " (1)"); err != nil {
		t.Fatalf("click Tasks tab: %v", err)
	}
	for _, want := range []string{locales.PanelTasksSubAgents(), "Fix the review", locales.ChildCardOpen()} {
		if !tt.HasText(want) {
			t.Fatalf("Tasks tab missing %q in %q", want, strings.Join(tt.Texts(), " | "))
		}
	}
}

func TestM4StatusBarDaemonStartStop(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	started := false
	stopped := false
	m.SetDaemonHooks(DaemonHooks{
		Start: func() (daemon.Status, error) {
			started = true
			return daemon.Status{Running: true, PID: 4242, ActiveSessions: 2, TotalSessions: 5}, nil
		},
		Stop: func() error {
			stopped = true
			return nil
		},
	})
	tt := newTester(t, m)

	if !tt.HasText(locales.DaemonStatusOffline()) {
		t.Fatalf("expected offline daemon pill in %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click(locales.DaemonStatusOffline()); err != nil {
		t.Fatalf("click daemon pill: %v", err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.DaemonMenuStart()); err != nil {
		t.Fatalf("click start daemon: %v", err)
	}
	tt.Frame()
	if !started || !m.daemonStatus.Running || m.daemonStatus.PID != 4242 {
		t.Fatalf("daemon did not start: started=%v status=%+v", started, m.daemonStatus)
	}
	if !tt.HasText(locales.DaemonStatusOnline() + " · 2") {
		t.Fatalf("expected online daemon pill with active count in %q", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click(locales.DaemonStatusOnline() + " · 2"); err != nil {
		t.Fatalf("click online daemon pill: %v", err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.DaemonMenuStop()); err != nil {
		t.Fatalf("click stop daemon: %v", err)
	}
	tt.Frame()
	if !stopped || m.daemonStatus.Running {
		t.Fatalf("daemon did not stop: stopped=%v status=%+v", stopped, m.daemonStatus)
	}
}
