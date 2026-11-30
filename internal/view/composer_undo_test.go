package view

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestComposerUndoAndRedoShortcut(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusDone
	sessions[0].Suggestion = "检查一下最新改动并跑测试"
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	// Focus composer and type two separate edits (>1s apart so undo doesn't coalesce).
	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type("hello ")
	tt.Advance(1200 * time.Millisecond)
	tt.Type("world")
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != "hello world" {
		t.Fatalf("draft before undo = %q, want %q", got, "hello world")
	}

	// Undo via Cmd+Z (or macOS Edit > Undo command).
	tt.Command("undo")
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != "hello " {
		t.Fatalf("draft after Command(undo) = %q, want %q", got, "hello ")
	}

	// Redo via Shift+Cmd+Z (macOS Edit > Redo command).
	tt.Command("redo")
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != "hello world" {
		t.Fatalf("draft after Command(redo) = %q, want %q", got, "hello world")
	}

	// Undo twice back to empty -> accept ghost text via Tab -> Undo must restore empty!
	tt.Command("undo")
	tt.Command("undo")
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != "" {
		t.Fatalf("draft after 2 undos = %q, want empty", got)
	}

	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != sessions[0].Suggestion {
		t.Fatalf("draft after Tab = %q, want %q", got, sessions[0].Suggestion)
	}

	tt.Command("undo")
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != "" {
		t.Fatalf("draft after undoing Tab ghost accept = %q, want empty", got)
	}

	// Redo brings the accepted ghost suggestion back, and Cmd+Z undoes again.
	tt.Command("redo")
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != sessions[0].Suggestion {
		t.Fatalf("draft after redo Tab ghost accept = %q, want %q", got, sessions[0].Suggestion)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != "" {
		t.Fatalf("draft after Cmd+Z = %q, want empty", got)
	}

	// Typing + programmatic @file mention insertion -> Cmd+Z undoes only the @file insertion!
	tt.Type("check ")
	tt.Frame()
	m.insertFileMention(sessions[0].ID, "internal/view/composer.go")
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != "check @internal/view/composer.go " {
		t.Fatalf("draft after @file mention = %q", got)
	}
	tt.Command("undo")
	tt.Frame()
	if got := *m.draft(sessions[0].ID); got != "check " {
		t.Fatalf("draft after undoing @file mention = %q, want %q", got, "check ")
	}
}
