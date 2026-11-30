package view

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestPinSortingTerminalDrawerAndRetryPrompt(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	// Put both sessions in the same project so pin sorting is tested directly.
	sessions[0].Cwd = "/src/app"
	sessions[0].Status = agent.StatusFailed
	sessions[0].Items = []agent.Item{{ID: "u1", Kind: agent.ItemUser, Text: "fix flaky test"}}
	sessions[1].Cwd = "/src/app"
	sessions[1].Pinned = false
	core.replace(sessions)

	m := NewModel(core)
	m.runShell = func(_ context.Context, _ string, cmd string, _ []string, onLine func(string)) int {
		onLine("FAIL: TestCache")
		return 1
	}
	tt := ui.NewTester(m.Root, 1280, 900)

	// Pin the second session and verify it sorts above the first within /src/app.
	m.Select(sessions[1].ID)
	tt.Frame()
	clickSessionMenu(t, tt, locales.PinSession())
	tt.Frame()
	rows := m.shownRows()
	if len(rows) < 2 || rows[0].ID != sessions[1].ID || !rows[0].Pinned {
		t.Fatalf("pinned session did not sort first: %+v", rows)
	}

	// Switch back to failed session, click Retry -> resends last user message.
	m.Select(sessions[0].ID)
	tt.Frame()
	if err := tt.Click(locales.RetryLast()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if sent := core.sentMessages(); len(sent) != 1 || sent[0].text != "fix flaky test" {
		t.Fatalf("retry sent = %+v", sent)
	}

	// Edit prompt loads message text back into the composer.
	if err := tt.Click(locales.EditPrompt() + " u1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if *m.draft(sessions[0].ID) != "fix flaky test" {
		t.Fatalf("draft = %q", *m.draft(sessions[0].ID))
	}
	*m.draft(sessions[0].ID) = ""

	// Toggle built-in terminal drawer, run a command, and quote its output into composer.
	m.ToggleTerminal()
	tt.Frame()
	tt.Advance(time.Second) // the drawer slides up
	m.termOf(sessions[0].ID).cmd = "go test ./..."
	tt.Frame()
	if err := tt.Click(locales.TerminalRun()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("FAIL: TestCache") || !tt.HasText("[exit 1]") {
		t.Fatalf("terminal output missing; texts = %q", tt.Texts())
	}
	if err := tt.Click(locales.TerminalSendToAgent()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	draft := *m.draft(sessions[0].ID)
	if !strings.Contains(draft, "go test ./...") || !strings.Contains(draft, "FAIL: TestCache") || !strings.Contains(draft, "exit 1") {
		t.Fatalf("quoted terminal draft = %q", draft)
	}
}
