package gitx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRevertFileAndCommitAll(t *testing.T) {
	g := testGit(t)
	repo := newRepo(t)
	ctx := ctxT(t)
	// Configure repo-local git author since testGit uses a temp HOME.
	if _, err := g.run(ctx, repo, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}

	// Modify tracked file and add an untracked file.
	readme := filepath.Join(repo, "README.md")
	if err := os.WriteFile(readme, []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sha1, err := g.CommitAll(ctx, repo, "add readme")
	if err != nil || sha1 == "" {
		t.Fatalf("CommitAll = %q, %v", sha1, err)
	}

	if err := os.WriteFile(readme, []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	untracked := filepath.Join(repo, "scratch.txt")
	if err := os.WriteFile(untracked, []byte("temp\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Reject path traversal.
	if err := g.RevertFile(ctx, repo, "../outside"); err == nil {
		t.Fatal("expected error for escaping path")
	}
	if err := g.RevertFile(ctx, repo, ".git/config"); err == nil {
		t.Fatal("expected error for .git path")
	}

	// Revert modified tracked file restores HEAD content.
	if err := g.RevertFile(ctx, repo, "README.md"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(readme)
	if err != nil || string(got) != "initial\n" {
		t.Fatalf("after revert README = %q, %v", got, err)
	}

	// Revert untracked file deletes it.
	if err := g.RevertFile(ctx, repo, "scratch.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(untracked); !os.IsNotExist(err) {
		t.Fatalf("untracked file still exists: %v", err)
	}

	// Blank commit message fails cleanly.
	if _, err := g.CommitAll(ctx, repo, "   "); err == nil {
		t.Fatal("expected error for blank commit message")
	}
}

func TestRevertPatchRevertsSingleHunkOnly(t *testing.T) {
	g := testGit(t)
	repo := newRepo(t)
	ctx := ctxT(t)
	if _, err := g.run(ctx, repo, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	orig := "line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10\n"
	path := filepath.Join(repo, "multi.txt")
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.CommitAll(ctx, repo, "add multi.txt"); err != nil {
		t.Fatal(err)
	}
	edited := "LINE1_MOD\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nLINE10_MOD\n"
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	// Revert only the first hunk, keeping LINE10_MOD intact.
	hunk1 := "--- a/multi.txt\n+++ b/multi.txt\n@@ -1,4 +1,4 @@\n-line1\n+LINE1_MOD\n line2\n line3\n line4\n"
	if err := g.RevertPatch(ctx, repo, hunk1); err != nil {
		t.Fatalf("RevertPatch: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nLINE10_MOD\n"
	if string(got) != want {
		t.Fatalf("after hunk revert:\ngot:\n%s\nwant:\n%s", string(got), want)
	}
}
