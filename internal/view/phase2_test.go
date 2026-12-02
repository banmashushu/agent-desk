package view

import (
	"path/filepath"
	"slices"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/changes"
	"agent-desk/internal/gitx"
	"agent-desk/locales"
)

func TestQueuedStripEditAndCancel(t *testing.T) {
	core := newFakeCore()
	aPNG := filepath.Join(t.TempDir(), "a.png")
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusWorking
	sessions[0].Queued = []agent.QueuedMessage{
		{ID: "q1", Text: "first follow-up", Files: []string{aPNG}},
		{ID: "q2", Text: "second follow-up"},
	}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)
	if !tt.HasText(locales.QueueTitle("2")) || !tt.HasText("first follow-up") {
		t.Fatalf("queued strip missing; texts = %q", tt.Texts())
	}

	// Edit first queued message: cancels q1 and puts its text & files into composer.
	if err := tt.Click(locales.QueueEdit()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if *m.draft("s-claude") != "first follow-up" || !slices.Equal(m.attached["s-claude"], []string{aPNG}) {
		t.Fatalf("draft=%q attached=%v", *m.draft("s-claude"), m.attached["s-claude"])
	}
	if !slices.Equal(core.control().canceledQ, []string{"q1"}) {
		t.Fatalf("canceledQ = %v", core.control().canceledQ)
	}

	// Cancel remaining queued message.
	if err := tt.Click(locales.QueueCancel()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Equal(core.control().canceledQ, []string{"q1", "q2"}) {
		t.Fatalf("canceledQ = %v", core.control().canceledQ)
	}
}

func TestQueuedStripSendNowButton(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusWorking
	sessions[0].Queued = []agent.QueuedMessage{
		{ID: "q1", Text: "urgent message"},
	}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)
	if err := tt.Click(locales.QueueSendNow()); err != nil {
		t.Fatalf("click send now: %v", err)
	}
	tt.Frame()
	if !slices.Equal(core.control().sentNowQ, []string{"q1"}) {
		t.Fatalf("sentNowQ = %v", core.control().sentNowQ)
	}
	if len(core.Sessions()[0].Queued) != 0 {
		t.Fatalf("remaining queued = %+v", core.Sessions()[0].Queued)
	}
}

func TestForkButtonAndSlashFork(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	clickSessionMenu(t, tt, locales.ForkSession())
	tt.Frame()
	if !slices.Equal(core.control().forked, []string{"s-claude"}) {
		t.Fatalf("forked = %v", core.control().forked)
	}
	if m.selected != "fork-1" {
		t.Fatalf("selected after fork = %q, want fork-1", m.selected)
	}
}

func TestDiffModalOpensSwitchesFilesAndMentions(t *testing.T) {
	core := newFakeCore()
	core.changes = map[string]changes.Result{
		"s-claude": {
			State: changes.Ready,
			Changes: gitx.Changes{
				Files: []gitx.FileChange{
					{Path: "a.go", Status: "modified", Added: 2, Deleted: 1},
					{Path: "b.go", Status: "added", Added: 1},
				},
				Patch: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,1 +1,2 @@\n-old\n+newA\n+extraA\ndiff --git a/b.go b/b.go\n--- /dev/null\n+++ b/b.go\n@@ -0,0 +1,1 @@\n+helloB\n",
			},
		},
	}
	m := NewModel(core)
	tt := newTester(t, m)

	if err := tt.Click(locales.ChangesExpand()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !m.diffOpen || !tt.HasText("newA") {
		t.Fatalf("diff modal did not open with a.go patch; open=%v texts=%q", m.diffOpen, tt.Texts())
	}

	// Switch to b.go inside the modal.
	clickLastNamed(t, tt, "b.go")
	tt.Frame()
	if m.diffFile != "b.go" || !tt.HasText("helloB") {
		t.Fatalf("diff modal did not switch to b.go; diffFile=%q texts=%q", m.diffFile, tt.Texts())
	}

	// Click @ inside the modal: closes modal and inserts @b.go into composer.
	clickLastNamed(t, tt, locales.ChangesMention("b.go"))
	tt.Frame()
	if m.diffOpen || *m.draft("s-claude") != "@b.go " {
		t.Fatalf("after modal mention: open=%v draft=%q", m.diffOpen, *m.draft("s-claude"))
	}
}
