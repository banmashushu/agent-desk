package gitx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func readT(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRevertingOneFileLeavesItsLookalikes takes a file name literally: a
// name that reads as a pattern reverts that file alone.
func TestRevertingOneFileLeavesItsLookalikes(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	for _, name := range []string{"[id].tsx", "i.tsx", " pad.txt"} {
		write(t, filepath.Join(repo, name), "first\n")
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "pages")
	for _, name := range []string{"[id].tsx", "i.tsx", " pad.txt"} {
		write(t, filepath.Join(repo, name), "edited\n")
	}
	if err := g.RevertFile(ctxT(t), repo, "[id].tsx"); err != nil {
		t.Fatal(err)
	}
	if got := readT(t, filepath.Join(repo, "[id].tsx")); got != "first\n" {
		t.Fatalf("[id].tsx = %q", got)
	}
	if got := readT(t, filepath.Join(repo, "i.tsx")); got != "edited\n" {
		t.Fatalf("i.tsx was reverted too: %q", got)
	}
	// A leading space is part of the name, not a typo to trim.
	if err := g.RevertFile(ctxT(t), repo, " pad.txt"); err != nil {
		t.Fatal(err)
	}
	if got := readT(t, filepath.Join(repo, " pad.txt")); got != "first\n" {
		t.Fatalf("' pad.txt' = %q", got)
	}
	if _, _, err := safeRepoPath(repo, "   "); err == nil {
		t.Fatal("a blank path was taken")
	}
}

// TestACheckpointKeepsTrackedFilesThatAreNowIgnored restores a file git
// tracks though .gitignore now names it, rather than deleting it.
func TestACheckpointKeepsTrackedFilesThatAreNowIgnored(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	write(t, filepath.Join(repo, "config.local"), "v1\n")
	gitT(t, repo, "add", "config.local")
	gitT(t, repo, "commit", "-q", "-m", "config")
	write(t, filepath.Join(repo, ".gitignore"), "config.local\n")
	write(t, filepath.Join(repo, "config.local"), "v2\n")
	ctx := ctxT(t)
	ref, err := g.SaveCheckpoint(ctx, repo, "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.RestoreCheckpoint(ctx, repo, ref); err != nil {
		t.Fatal(err)
	}
	if got := readT(t, filepath.Join(repo, "config.local")); got != "v2\n" {
		t.Fatalf("config.local = %q", got)
	}
}

// mustCreate cuts a worktree for a test, and stops it if that fails: with
// no worktree, its path is empty, and the test would work in the
// developer's own checkout.
func mustCreate(t *testing.T, w interface {
	Create(ctx context.Context, dir, title string) (Worktree, error)
}, repo, title string) Worktree {
	t.Helper()
	wt, err := w.Create(ctxT(t), repo, title)
	if err != nil || wt.Path == "" {
		t.Fatalf("cutting worktree %q: %v", title, err)
	}
	return wt
}

// TestCommentsThatFailToLoadSaySo keeps the PR, and marks its comments
// as not read, when gh reads the PR but not its comments.
func TestCommentsThatFailToLoadSaySo(t *testing.T) {
	repo := newRepo(t)
	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = pr ]; then echo '{\"number\":7,\"title\":\"Fix\",\"url\":\"u\",\"state\":\"OPEN\",\"baseRefName\":\"main\",\"headRefName\":\"x\"}'; exit 0; fi\necho 'HTTP 503: unavailable' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	g := testGit(t)
	g.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	pr, err := g.CurrentPRReview(ctxT(t), repo)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 7 || !pr.CommentsFailed || len(pr.ReviewComments) != 0 {
		t.Fatalf("pr = %+v", pr)
	}
}

// TestACheckpointKeepsWorkOnFilesFlaggedInTheIndex snapshots a file as it
// is on disk though the index says to assume it unchanged, so a restore
// does not put an older copy over the work.
func TestACheckpointKeepsWorkOnFilesFlaggedInTheIndex(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	gitT(t, repo, "update-index", "--assume-unchanged", "a.txt")
	write(t, filepath.Join(repo, "a.txt"), "local work\n")
	ctx := ctxT(t)
	ref, err := g.SaveCheckpoint(ctx, repo, "s1", "t2")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.RestoreCheckpoint(ctx, repo, ref); err != nil {
		t.Fatal(err)
	}
	if got := readT(t, filepath.Join(repo, "a.txt")); got != "local work\n" {
		t.Fatalf("a.txt = %q", got)
	}
}

// TestChangesNameTheRepositoryTop gives the top the paths are from, though
// asked from a folder under it.
func TestChangesNameTheRepositoryTop(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	sub := filepath.Join(repo, "pkg")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	ch, err := g.Changes(ctxT(t), sub, "")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Root != real(t, repo) {
		t.Fatalf("root = %q, want %q", ch.Root, real(t, repo))
	}
}
