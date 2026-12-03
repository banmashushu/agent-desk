package view

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestEditResendWhileBusyInterruptsAndSendsRevisedPrompt(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusWorking
	sessions[0].Items = []agent.Item{
		{ID: "u-typo", Kind: agent.ItemUser, Text: "install typo"},
	}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	// Clicking Edit on a user message while busy activates edit-resend mode.
	if err := tt.Click(locales.EditPrompt() + " u-typo"); err != nil {
		t.Fatalf("click edit prompt: %v", err)
	}
	tt.Frame()
	if !m.editResend["s-claude"] || *m.draft("s-claude") != "install typo" {
		t.Fatalf("editResend=%v draft=%q", m.editResend["s-claude"], *m.draft("s-claude"))
	}
	if !tt.HasText(locales.EditResendChip()) {
		t.Fatalf("missing edit-resend chip; texts=%q", tt.Texts())
	}

	// Sending revised prompt interrupts the running turn and sends the edited text.
	*m.draft("s-claude") = "install fixed"
	if err := m.sendFrom("s-claude"); err != nil {
		t.Fatal(err)
	}
	if m.editResend["s-claude"] {
		t.Fatal("editResend flag should clear after sending")
	}
	if len(core.ctl.interrupts) != 1 || core.ctl.interrupts[0] != "s-claude" {
		t.Fatalf("expected interrupt before resend, got %v", core.ctl.interrupts)
	}
	if len(core.sent) != 1 || core.sent[0].text != "install fixed" {
		t.Fatalf("sent = %+v", core.sent)
	}

	// Clicking cancel chip while busy exits edit-resend without interrupting.
	sessions = core.Sessions()
	sessions[0].Status = agent.StatusWorking
	core.replace(sessions)
	m.Refresh()
	tt.Frame()
	if err := tt.Click(locales.EditPrompt() + " u-typo"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.EditResendCancel()); err != nil {
		t.Fatalf("click cancel edit-resend: %v", err)
	}
	tt.Frame()
	if m.editResend["s-claude"] {
		t.Fatal("expected editResend cleared after cancel")
	}
	if len(core.ctl.interrupts) != 1 {
		t.Fatalf("canceling edit-resend must not interrupt, got %v", core.ctl.interrupts)
	}

	// Pressing Escape in the composer also cancels edit-resend without interrupting.
	if err := tt.Click(locales.EditPrompt() + " u-typo"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if m.editResend["s-claude"] {
		t.Fatal("expected Escape to clear editResend")
	}
	if len(core.ctl.interrupts) != 1 {
		t.Fatalf("Escape must not interrupt, got %v", core.ctl.interrupts)
	}
}

func TestInterruptedTurnRendersDividerNote(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Items = []agent.Item{
		{ID: "u-1", Kind: agent.ItemUser, Text: "first attempt"},
		{ID: "a-1", Kind: agent.ItemAgent, Text: "partial reply"},
		{ID: "n-int-1", Kind: agent.ItemNote, Local: true, Code: agent.NoteInterrupted, Text: "replaced"},
		{ID: "u-2", Kind: agent.ItemUser, Text: "revised attempt"},
	}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)
	if !tt.HasText(locales.NoteInterruptedReplaced()) {
		t.Fatalf("missing replaced interrupt divider; texts=%q", tt.Texts())
	}

	sessions = core.Sessions()
	sessions[0].Items = append(sessions[0].Items,
		agent.Item{ID: "n-int-2", Kind: agent.ItemNote, Local: true, Code: agent.NoteInterrupted},
	)
	core.replace(sessions)
	m.Refresh()
	tt.Frame()
	if !tt.HasText(locales.NoteInterrupted()) {
		t.Fatalf("missing manual stop interrupt divider; texts=%q", tt.Texts())
	}
}
