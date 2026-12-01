package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/locales"
)

func TestCodePreviewReviewCommentQueueEditAndSend(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(path, []byte("package main\n\nfunc run() {\n\tprintln(\"hi\")\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	m.OpenCodePreviewAtLine("s-claude", dir, "main.go", 3)
	tt.Frame()

	// Add a review comment from Code Previewer.
	if err := tt.Click(locales.ReviewAddComment()); err != nil {
		t.Fatalf("click add comment: %v", err)
	}
	tt.Frame()
	m.codePreview.commentDraft = "Handle error return here"
	tt.Frame()
	if err := tt.Click(locales.DiffCommentSave()); err != nil {
		t.Fatalf("save review comment: %v", err)
	}
	tt.Frame()

	if got := m.diffComments["s-claude"]; len(got) != 1 || got[0].File != "main.go" || got[0].Line != 3 {
		t.Fatalf("diffComments = %+v", got)
	}

	// Edit comment body in place.
	m.updateDiffComment("s-claude", m.diffComments["s-claude"][0].ID, "Return wrapped error instead")
	if m.diffComments["s-claude"][0].Body != "Return wrapped error instead" {
		t.Fatalf("updated comment = %+v", m.diffComments["s-claude"][0])
	}

	// Close preview -> pending review strip shows above composer and sends structured prompt.
	m.codePreview.open = false
	tt.Frame()
	if !tt.HasText(locales.ReviewPendingBanner("1")) {
		t.Fatalf("expected pending review banner above composer: %q", tt.Texts())
	}
	if err := tt.Click(locales.DiffSendComments("1")); err != nil {
		t.Fatalf("send review comments: %v", err)
	}
	tt.Frame()
	sent := core.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].text, "`main.go:3`") || !strings.Contains(sent[0].text, "Return wrapped error instead") {
		t.Fatalf("sent = %+v", sent)
	}
}

// A comment's ID is never given again, even when one before it is gone:
// editing or deleting one touches only that one.
func TestReviewCommentIDsAreNeverReused(t *testing.T) {
	m := NewModel(newFakeCore())
	m.addDiffComment("s-claude", "a.go", 1, false, "", "first")
	m.addDiffComment("s-claude", "a.go", 2, false, "", "second")
	m.removeDiffComment("s-claude", m.diffComments["s-claude"][0].ID)
	m.addDiffComment("s-claude", "a.go", 3, false, "", "third")
	list := m.diffComments["s-claude"]
	if len(list) != 2 || list[0].ID == list[1].ID {
		t.Fatalf("comments = %+v", list)
	}
	m.updateDiffComment("s-claude", list[1].ID, "third, edited")
	if got := m.diffComments["s-claude"]; got[0].Body != "second" || got[1].Body != "third, edited" {
		t.Fatalf("comments = %+v", got)
	}
	m.removeDiffComment("s-claude", list[1].ID)
	if got := m.diffComments["s-claude"]; len(got) != 1 || got[0].Body != "second" {
		t.Fatalf("comments = %+v", got)
	}
}
