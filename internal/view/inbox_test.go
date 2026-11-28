package view

import (
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// twoWaitingCore has actions waiting in both sessions: one in the Claude
// session, two in the Codex one.
func twoWaitingCore() *fakeCore {
	core := waitingCore()
	sessions := core.Sessions()
	sessions[0] = sessions[0].WithStatus(agent.StatusWaiting, time.Time{}).WithApproval(agent.Approval{
		ID: "c1", Kind: agent.ApprovalFileChange, Title: "edit main.go", Options: []agent.Decision{agent.Allow, agent.Deny},
	})
	sessions[1] = sessions[1].WithApproval(agent.Approval{
		ID: "a2", Kind: agent.ApprovalCommand, Title: "go test ./...", Options: []agent.Decision{agent.AllowForSession},
	})
	core.replace(sessions)
	return core
}

func TestWaitingSessionsCountEveryAction(t *testing.T) {
	waiting, total := waitingSessions(twoWaitingCore().Sessions())
	if total != 3 || len(waiting) != 2 || waiting[0].ID != "s-claude" || waiting[1].ID != "s-codex" {
		t.Fatalf("waiting = %d sessions, %d actions", len(waiting), total)
	}
	if waiting, total := waitingSessions(newFakeCore().Sessions()); total != 0 || len(waiting) != 0 {
		t.Fatal("nothing waits")
	}
}

func TestTheInboxAnswersAnySession(t *testing.T) {
	core := twoWaitingCore()
	sessions := core.Sessions()
	core.replace(append(sessions, agent.Snapshot{ID: "s-quiet", Title: "Quiet task", Provider: agent.Codex}))
	m := NewModel(core)
	m.Select("s-quiet") // no card in the transcript shares the inbox's buttons
	tt := newTester(t, m)
	if !hasExactText(tt, "3") || !hasExactText(tt, "2") || !hasExactText(tt, "1") {
		t.Fatalf("the badge and rows count what waits: %q", tt.Texts())
	}
	if err := tt.Click(locales.TitleBarInbox()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second) // the drawer slides in
	for _, want := range []string{locales.InboxTitle(), "edit main.go", "rm -rf build", "go test ./...", locales.ApprovalAllowSession()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q", want)
		}
	}
	if err := tt.Click(locales.ApprovalAllowSession()); err != nil {
		t.Fatal(err)
	}
	if got := core.control().responses; len(got) != 1 || got[0] != (response{"s-codex", "a2", agent.AllowForSession}) {
		t.Fatalf("responses = %+v", got)
	}
	if err := tt.Click(locales.InboxOpen("Claude task")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.selected != "s-claude" || m.inboxOpen {
		t.Fatalf("opening a session selects it and closes the inbox: %q %v", m.selected, m.inboxOpen)
	}
}

func TestAnEmptyInboxSaysSo(t *testing.T) {
	m := NewModel(newFakeCore())
	tt := newTester(t, m)
	if err := tt.Click(locales.TitleBarInbox()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second) // the drawer slides in
	if !tt.HasText(locales.InboxEmpty()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}
