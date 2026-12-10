package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSaveAndRestoreCheckpointPreservesHistoryAndIgnored(t *testing.T) {
	g := testGit(t)
	repo := newRepo(t)
	ctx := ctxT(t)
	if _, err := g.run(ctx, repo, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	writeFile := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Create .gitignore and an ignored file, plus tracked and untracked files.
	writeFile(".gitignore", "ignored.log\n")
	writeFile("ignored.log", "keep me\n")
	writeFile("main.go", "package main\n// v1\n")
	if _, err := g.CommitAll(ctx, repo, "initial"); err != nil {
		t.Fatal(err)
	}
	headBefore, err := g.run(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	// Simulate dirty working tree before turn: modified tracked file + untracked note.
	writeFile("main.go", "package main\n// v2 before agent\n")
	writeFile("draft.txt", "before agent\n")

	ref, err := g.SaveCheckpoint(ctx, repo, "s-1", "u-1")
	if err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}
	if !strings.HasPrefix(ref, checkpointRefPrefix) {
		t.Fatalf("unexpected ref %q", ref)
	}

	// Simulate agent making unwanted edits, deleting draft.txt, and creating junk.go.
	writeFile("main.go", "package main\n// broken by agent\n")
	_ = os.Remove(filepath.Join(repo, "draft.txt"))
	writeFile("junk.go", "package main\n")

	// DiffCheckpoint lists all 3 changed files (main.go, draft.txt, junk.go) before restore.
	diffFiles, err := g.DiffCheckpoint(ctx, repo, ref)
	if err != nil {
		t.Fatalf("DiffCheckpoint: %v", err)
	}
	if len(diffFiles) != 3 {
		t.Fatalf("DiffCheckpoint = %+v, want 3 changed files", diffFiles)
	}

	// Restore checkpoint.
	if err := g.RestoreCheckpoint(ctx, repo, ref); err != nil {
		t.Fatalf("RestoreCheckpoint: %v", err)
	}

	gotMain, err := os.ReadFile(filepath.Join(repo, "main.go"))
	if err != nil || string(gotMain) != "package main\n// v2 before agent\n" {
		t.Fatalf("main.go = %q, err=%v", string(gotMain), err)
	}
	gotDraft, err := os.ReadFile(filepath.Join(repo, "draft.txt"))
	if err != nil || string(gotDraft) != "before agent\n" {
		t.Fatalf("draft.txt = %q, err=%v", string(gotDraft), err)
	}
	if _, err := os.Stat(filepath.Join(repo, "junk.go")); !os.IsNotExist(err) {
		t.Fatalf("junk.go should be removed, stat err=%v", err)
	}
	gotIgnored, err := os.ReadFile(filepath.Join(repo, "ignored.log"))
	if err != nil || string(gotIgnored) != "keep me\n" {
		t.Fatalf("ignored.log should be preserved, got %q err=%v", string(gotIgnored), err)
	}
	headAfter, err := g.run(ctx, repo, "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(headAfter) != strings.TrimSpace(headBefore) {
		t.Fatalf("HEAD moved: before=%q after=%q", headBefore, headAfter)
	}

	// Reject malformed refs.
	if err := g.RestoreCheckpoint(ctx, repo, "refs/heads/main"); err == nil {
		t.Fatal("expected rejection of non-checkpoint ref")
	}
	if _, err := g.SaveCheckpoint(ctx, repo, "../bad", "u-1"); err == nil {
		t.Fatal("expected rejection of bad session id")
	}
}

// TestRestoreCheckpointKeepsStagedOnlyEdits stages new content, puts the disk
// copy back to the checkpoint's, and restores: the preview lists nothing to
// change, so the restore must not change anything either, the index included.
func TestRestoreCheckpointKeepsStagedOnlyEdits(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)
	ref, err := g.SaveCheckpoint(ctx, repo, "s1", "staged")
	if err != nil {
		t.Fatal(err)
	}
	orig := readT(t, filepath.Join(repo, "a.txt"))
	write(t, filepath.Join(repo, "a.txt"), "staged work\n")
	gitT(t, repo, "add", "a.txt")
	write(t, filepath.Join(repo, "a.txt"), orig)

	files, err := g.DiffCheckpoint(ctx, repo, ref)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("preview = %+v, want no changes", files)
	}
	if err := g.RestoreCheckpoint(ctx, repo, ref); err != nil {
		t.Fatal(err)
	}
	staged, err := g.run(ctx, repo, "show", ":a.txt")
	if err != nil || staged != "staged work\n" {
		t.Fatalf("staged a.txt = %q, err=%v; restore wiped the index", staged, err)
	}
	if got := readT(t, filepath.Join(repo, "a.txt")); got != orig {
		t.Fatalf("a.txt = %q, want %q", got, orig)
	}
}

func TestSaveCheckpointWithGPGSignEnabled(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)
	if _, err := g.run(ctx, repo, "config", "commit.gpgsign", "true"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "gpg.program", "/nonexistent/gpg-must-not-run"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "a.txt"), "dirty with gpgsign enabled\n")

	ref, err := g.SaveCheckpoint(ctx, repo, "s-gpg", "t-1")
	if err != nil {
		t.Fatalf("SaveCheckpoint with commit.gpgsign=true failed: %v", err)
	}
	if !strings.HasPrefix(ref, checkpointRefPrefix) {
		t.Fatalf("unexpected ref %q", ref)
	}
}

func TestTempIndexPathUsesPrivateDirAndCleansLockFiles(t *testing.T) {
	idxPath, cleanup, err := tempIndexPath()
	if err != nil {
		t.Fatalf("tempIndexPath: %v", err)
	}
	dir := filepath.Dir(idxPath)
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat temp index dir: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("%q is not a directory", dir)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("temp index dir perm = %o, want 0700", info.Mode().Perm())
	}
	// Simulate git creating both index and a leftover index.lock file.
	if err := os.WriteFile(idxPath, []byte("idx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(idxPath+".lock", []byte("lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("temp index dir %q still exists after cleanup (err=%v)", dir, err)
	}
}

func TestRevertPatchRejectsPathTraversalAndDotGit(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)

	badPatches := []struct {
		name  string
		patch string
	}{
		{
			name:  "parent traversal",
			patch: "--- a/../outside.txt\n+++ b/../outside.txt\n@@ -1 +1 @@\n-old\n+new\n",
		},
		{
			name:  "absolute path",
			patch: "--- /etc/passwd\n+++ /etc/passwd\n@@ -1 +1 @@\n-old\n+new\n",
		},
		{
			name:  "dot git config",
			patch: "--- a/.git/config\n+++ b/.git/config\n@@ -1 +1 @@\n-old\n+new\n",
		},
	}
	for _, tc := range badPatches {
		t.Run(tc.name, func(t *testing.T) {
			err := g.RevertPatch(ctx, repo, tc.patch)
			if !errors.Is(err, ErrBadPath) {
				t.Fatalf("RevertPatch(%s) err = %v, want ErrBadPath", tc.name, err)
			}
		})
	}
}
