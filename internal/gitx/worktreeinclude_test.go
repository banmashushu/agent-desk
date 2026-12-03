package gitx

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWorktreeIncludeCopiesIgnoredEnvFiles(t *testing.T) {
	repo := t.TempDir()
	wtRoot := t.TempDir()
	g := Git{Path: "git"}
	ctx := context.Background()

	run := func(args ...string) {
		t.Helper()
		if _, err := g.run(ctx, repo, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Tester")
	run("config", "user.email", "tester@example.com")

	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env.local\nsecrets/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".worktreeinclude"), []byte("# local configs\n.env.local\nsecrets/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".gitignore", ".worktreeinclude", "README.md")
	run("commit", "-m", "init")

	// Create untracked/ignored local files that should be copied into new worktrees.
	if err := os.WriteFile(filepath.Join(repo, ".env.local"), []byte("API_URL=http://localhost:8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "secrets", "dev.json"), []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "other.tmp"), []byte("ignore me"), 0o644); err != nil {
		t.Fatal(err)
	}

	wts := Worktrees{Git: g, Root: wtRoot}
	wt, err := wts.Create(ctx, repo, "feature")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer func() { _ = wts.Remove(ctx, wt) }()

	gotEnv, err := os.ReadFile(filepath.Join(wt.Path, ".env.local"))
	if err != nil || string(gotEnv) != "API_URL=http://localhost:8080\n" {
		t.Fatalf(".env.local not copied: (%q, %v)", string(gotEnv), err)
	}
	gotSec, err := os.ReadFile(filepath.Join(wt.Path, "secrets", "dev.json"))
	if err != nil || string(gotSec) != `{"ok":true}` {
		t.Fatalf("secrets/dev.json not copied: (%q, %v)", string(gotSec), err)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "other.tmp")); err == nil {
		t.Fatal("other.tmp should not have been copied")
	}
}
