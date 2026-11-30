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
