package view

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenNewSessionDraftFromDeepLink(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	homeDir := t.TempDir()
	defaultDir := filepath.Join(homeDir, "default-repo")
	targetDir := filepath.Join(homeDir, "target-repo")
	notADir := filepath.Join(homeDir, "readme.txt")
	if err := os.MkdirAll(defaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notADir, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.home = homeDir
	m.lastCwd = defaultDir

	tt := newTester(t, m)

	// 1. Existing directory + prompt opens draft, fills composer, does NOT start/send.
	m.OpenNewSessionDraft(targetDir, "Jira PROJ-123: investigate timeout")
	tt.Frame()
	if !m.newSession.open || m.selected != draftSessionID {
		t.Fatalf("expected draft open and selected, got open=%v selected=%q", m.newSession.open, m.selected)
	}
	if m.newSession.cwd != targetDir {
		t.Fatalf("draft cwd = %q, want %q", m.newSession.cwd, targetDir)
	}
	if got := *m.draft(draftSessionID); got != "Jira PROJ-123: investigate timeout" {
		t.Fatalf("draft prompt = %q, want Jira prompt", got)
	}
	if len(core.requests) != 0 || len(core.sentMessages()) != 0 {
		t.Fatalf("deep link must not start session or send prompt; requests=%d sent=%d", len(core.requests), len(core.sentMessages()))
	}

	// 2. Tilde path expands against home when it points to an existing directory.
	m.OpenNewSessionDraft("~/target-repo", "from tilde")
	tt.Frame()
	if m.newSession.cwd != targetDir || *m.draft(draftSessionID) != "from tilde" {
		t.Fatalf("tilde expansion failed: cwd=%q draft=%q", m.newSession.cwd, *m.draft(draftSessionID))
	}

	// 3. Non-existent path, regular file, or relative path falls back to default directory.
	for _, bad := range []string{
		filepath.Join(homeDir, "does-not-exist"),
		notADir,
		"relative/path",
		"",
	} {
		m.OpenNewSessionDraft(bad, "fallback prompt")
		tt.Frame()
		if m.newSession.cwd != defaultDir {
			t.Fatalf("path %q: cwd = %q, want default %q", bad, m.newSession.cwd, defaultDir)
		}
		if *m.draft(draftSessionID) != "fallback prompt" {
			t.Fatalf("path %q: prompt = %q", bad, *m.draft(draftSessionID))
		}
	}

	// 4. Bare agentdesk://new (empty path & empty prompt) opens an empty draft.
	m.OpenNewSessionDraft("", "")
	tt.Frame()
	if m.newSession.cwd != defaultDir {
		t.Fatalf("bare link cwd = %q, want %q", m.newSession.cwd, defaultDir)
	}
	if *m.draft(draftSessionID) != "" {
		t.Fatalf("bare link should clear previous draft text, got %q", *m.draft(draftSessionID))
	}

	// 5. While a worktree session is actively being created, do NOT overwrite that draft.
	m.OpenNewSessionDraft(targetDir, "worktree task in progress")
	tt.Frame()
	m.newSession.creating = true
	m.selected = "s-claude" // switch away to verify it also re-focuses the creating draft

	m.OpenNewSessionDraft(defaultDir, "should not overwrite")
	tt.Frame()
	if m.selected != draftSessionID || !m.newSession.open {
		t.Fatalf("expected creating draft to be brought back into focus, selected=%q open=%v", m.selected, m.newSession.open)
	}
	if m.newSession.cwd != targetDir {
		t.Fatalf("creating draft cwd overwritten: got %q, want %q", m.newSession.cwd, targetDir)
	}
	if *m.draft(draftSessionID) != "worktree task in progress" {
		t.Fatalf("creating draft prompt overwritten: got %q", *m.draft(draftSessionID))
	}
}
