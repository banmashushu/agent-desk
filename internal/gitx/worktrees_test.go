package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestASessionGetsItsOwnWorktree(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	sub := filepath.Join(repo, "pkg")
	os.Mkdir(sub, 0o755)
	write(t, filepath.Join(repo, "a.txt"), "uncommitted\n")
	root := filepath.Join(t.TempDir(), "worktrees")
	w := Worktrees{Git: g, Root: root}
	wt, err := w.Create(ctxT(t), sub, "Parser tests")
	if err != nil {
		t.Fatal(err)
	}
	if !wt.SourceDirty || !strings.HasPrefix(wt.Branch, "agent-desk/parser-tests-") || len(wt.Base) != 40 {
		t.Fatalf("worktree = %+v", wt)
	}
	if !strings.HasPrefix(wt.Path, root) || filepath.Base(wt.Cwd) != "pkg" || filepath.Dir(wt.Cwd) != wt.Path {
		t.Fatalf("paths = %q / %q", wt.Path, wt.Cwd)
	}
	data, _ := os.ReadFile(filepath.Join(wt.Path, "a.txt"))
	if string(data) != "one\ntwo\n" {
		t.Fatalf("the worktree has the committed file, not the uncommitted change: %q", data)
	}
	if info, err := os.Stat(root); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the worktree root is private: %v", err)
	}
	if _, err := w.Create(ctxT(t), t.TempDir(), "x"); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("outside a repository = %v", err)
	}
}
