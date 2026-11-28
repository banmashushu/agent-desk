package gitx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func testGit(t *testing.T) Git {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	return Git{Path: path, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}}
}

// newRepo makes a repository with one commit of a.txt and b.txt.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "a.txt"), "one\ntwo\n")
	write(t, filepath.Join(dir, "b.txt"), "gone soon\n")
	run("add", ".")
	run("commit", "-q", "-m", "first")
	return dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func real(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRootAndHead(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := g.Root(ctxT(t), sub)
	if err != nil || real(t, root) != real(t, repo) {
		t.Fatalf("root = %q, %v", root, err)
	}
	head, err := g.Head(ctxT(t), repo)
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(head) {
		t.Fatalf("head = %q, %v", head, err)
	}
	if _, err := g.Root(ctxT(t), t.TempDir()); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("not a repo = %v", err)
	}
}

func TestAWorktreeComesAndGoesOnlyWhenClean(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	head, _ := g.Head(ctxT(t), repo)
	path := filepath.Join(t.TempDir(), "wt")
	if err := g.AddWorktree(ctxT(t), repo, path, "agent-desk/tests-abc123", head); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(path, "a.txt")); err != nil {
		t.Fatalf("the worktree has the files: %v", err)
	}
	if dirty, err := g.Dirty(ctxT(t), path); err != nil || dirty {
		t.Fatalf("fresh worktree dirty = %v, %v", dirty, err)
	}
	write(t, filepath.Join(path, "new.txt"), "x\n")
	if dirty, _ := g.Dirty(ctxT(t), path); !dirty {
		t.Fatal("an untracked file makes it dirty")
	}
	if err := g.RemoveWorktree(ctxT(t), repo, path); err == nil {
		t.Fatal("a dirty worktree is never removed")
	}
	os.Remove(filepath.Join(path, "new.txt"))
	if err := g.RemoveWorktree(ctxT(t), repo, path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a clean worktree is removed")
	}
	if err := g.AddWorktree(ctxT(t), repo, path, "--evil", head); err == nil {
		t.Fatal("a branch name that reads as a flag is refused")
	}
}

func TestHooksNeverRun(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	marker := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	write(t, hook, "#!/bin/sh\ntouch "+marker+"\n")
	os.Chmod(hook, 0o755)
	head, _ := g.Head(ctxT(t), repo)
	if err := g.AddWorktree(ctxT(t), repo, filepath.Join(t.TempDir(), "wt"), "agent-desk/h-1", head); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a repository hook ran")
	}
}

func TestChangesSinceTheBase(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	base, _ := g.Head(ctxT(t), repo)
	write(t, filepath.Join(repo, "a.txt"), "one\nTWO\nthree\n")
	os.Remove(filepath.Join(repo, "b.txt"))
	write(t, filepath.Join(repo, "c.txt"), "new file\n")
	write(t, filepath.Join(repo, "blob.bin"), "a\x00b")
	ch, err := g.Changes(ctxT(t), repo, base)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]FileChange{}
	for _, f := range ch.Files {
		got[f.Path] = f
	}
	if a := got["a.txt"]; a.Status != "modified" || a.Added != 2 || a.Deleted != 1 {
		t.Fatalf("a.txt = %+v", a)
	}
	if b := got["b.txt"]; b.Status != "deleted" || b.Deleted != 1 {
		t.Fatalf("b.txt = %+v", b)
	}
	if c := got["c.txt"]; c.Status != "added" || c.Added != 1 {
		t.Fatalf("c.txt = %+v", c)
	}
	if bin := got["blob.bin"]; bin.Status != "added" || !bin.Binary {
		t.Fatalf("blob.bin = %+v", bin)
	}
	for _, want := range []string{"diff --git a/a.txt b/a.txt", "+TWO", "diff --git a/c.txt b/c.txt", "+new file", "new file mode"} {
		if !strings.Contains(ch.Patch, want) {
			t.Errorf("patch lacks %q:\n%s", want, ch.Patch)
		}
	}
}

func TestBranchNames(t *testing.T) {
	cases := map[[2]string]string{
		{"Add tests for the Parser!", "abcdef123456"}: "agent-desk/add-tests-for-the-parser-abcdef12",
		{"给解析器加测试", "zz9"}:                            "agent-desk/task-zz9",
		{strings.Repeat("long ", 30), "id"}:           "agent-desk/" + strings.TrimSuffix(strings.Repeat("long-", 8), "-") + "-id",
	}
	for in, want := range cases {
		if got := BranchName(in[0], in[1]); got != want {
			t.Errorf("BranchName(%q) = %q, want %q", in[0], got, want)
		}
	}
}
