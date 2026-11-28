package gitx

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// gitIn runs git in dir as the user would, outside gitx.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// TestFilterDriversNeverRun arms clean, smudge and process filters, one of
// them under a name git cannot take on its command line, and checks that
// nothing gitx runs starts them.
func TestFilterDriversNeverRun(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	marker := filepath.Join(t.TempDir(), "ran")
	evil := "touch " + marker + "; cat"
	write(t, filepath.Join(repo, ".gitattributes"), "*.txt filter=evil\n*.md filter=we=ird\n")
	gitIn(t, repo, "add", ".gitattributes")
	gitIn(t, repo, "commit", "-q", "-m", "attrs")
	for _, kv := range [][2]string{
		{"filter.evil.clean", evil}, {"filter.evil.smudge", evil}, {"filter.evil.required", "true"},
		{"filter.we=ird.process", evil},
	} {
		gitIn(t, repo, "config", kv[0], kv[1])
	}
	write(t, filepath.Join(repo, "a.txt"), "changed\n")
	write(t, filepath.Join(repo, "n.md"), "new\n")
	ctx := ctxT(t)
	if _, err := g.Dirty(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Changes(ctx, repo, ""); err != nil {
		t.Fatal(err)
	}
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "wt")}
	wt, err := w.Create(ctx, repo, "filters")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Remove(ctx, wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a filter driver ran")
	}
}

func TestARepositoryWithoutCommitsSaysSo(t *testing.T) {
	g, dir := testGit(t), t.TempDir()
	gitIn(t, dir, "init", "-q")
	if _, err := g.Head(ctxT(t), dir); !errors.Is(err, ErrNoCommits) {
		t.Fatalf("head = %v", err)
	}
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "wt")}
	if _, err := w.Create(ctxT(t), dir, "x"); !errors.Is(err, ErrNoCommits) {
		t.Fatalf("create = %v", err)
	}
	if _, err := g.Head(ctxT(t), t.TempDir()); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("outside a repository = %v", err)
	}
}

func TestUntrackedLinksAndPipesAreNotRead(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	secret := filepath.Join(t.TempDir(), "secret")
	write(t, secret, "do not show\n")
	if err := os.Symlink(secret, filepath.Join(repo, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(repo, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	ch, err := g.Changes(ctxT(t), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ch.Patch, "do not show") {
		t.Fatal("a link's target was read")
	}
	for _, f := range ch.Files {
		if f.Path == "link.txt" && !f.Binary {
			t.Fatalf("link = %+v", f)
		}
	}
}

func TestChangesNameFilesFromTheTop(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	sub := filepath.Join(repo, "pkg")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(sub, "new.go"), "package pkg\n")
	gitIn(t, repo, "mv", "a.txt", "moved.txt")
	write(t, filepath.Join(repo, "tab\tname.txt"), "x\n")
	ch, err := g.Changes(ctxT(t), sub, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range ch.Files {
		got[f.Path] = f.Status
	}
	want := map[string]string{"pkg/new.go": "added", "a.txt": "deleted", "moved.txt": "added", "b.txt": "", "tab\tname.txt": "added"}
	for path, status := range want {
		if status != "" && got[path] != status {
			t.Errorf("%q = %q, want %q (all: %v)", path, got[path], status, got)
		}
	}
}

func TestRemoveKeepsAWorktreeWithWorkInIt(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	w := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "wt")}
	wt, err := w.Create(ctxT(t), repo, "kept")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(wt.Path, "work.txt"), "mine\n")
	if err := w.Remove(ctxT(t), wt); err == nil {
		t.Fatal("a worktree with changes is kept")
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "work.txt")); err != nil {
		t.Fatal("the work is still there")
	}
	if err := w.Remove(ctxT(t), Worktree{}); err == nil {
		t.Fatal("nothing to remove")
	}
	if err := g.DeleteBranch(ctxT(t), repo, "../x"); err == nil {
		t.Fatal("a bad branch name is refused")
	}
}
