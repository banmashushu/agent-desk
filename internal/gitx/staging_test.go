package gitx

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func pathsOf(files []FileChange) string {
	var out []string
	for _, f := range files {
		mark := f.Status
		if f.Untracked {
			mark = "untracked"
		}
		out = append(out, f.Path+":"+mark)
	}
	return strings.Join(out, ",")
}

func authored(t *testing.T, g Git, repo string) {
	t.Helper()
	for _, kv := range [][2]string{{"user.name", "Test"}, {"user.email", "test@example.com"}} {
		if _, err := g.run(ctxT(t), repo, "config", kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
}

func TestChangesTellStagedFromUnstaged(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)
	write(t, filepath.Join(repo, "a.txt"), "one\nTWO\n")
	os.Remove(filepath.Join(repo, "b.txt"))
	write(t, filepath.Join(repo, "d.txt"), "staged new\n")
	if err := g.Stage(ctx, repo, []string{"a.txt", "b.txt", "d.txt"}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "a.txt"), "one\nTWO\nthree\n") // partly staged
	write(t, filepath.Join(repo, "c.txt"), "untracked\n")
	ch, err := g.Changes(ctx, repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Split {
		t.Fatal("the changes are not split")
	}
	if got := pathsOf(ch.Staged); got != "a.txt:modified,b.txt:deleted,d.txt:added" {
		t.Fatalf("staged = %s", got)
	}
	if got := pathsOf(ch.Unstaged); got != "a.txt:modified,c.txt:untracked" {
		t.Fatalf("unstaged = %s", got)
	}
	if !strings.Contains(ch.StagedPatch, "+TWO") || strings.Contains(ch.StagedPatch, "+three") || !strings.Contains(ch.StagedPatch, "+staged new") {
		t.Fatalf("staged patch:\n%s", ch.StagedPatch)
	}
	if !strings.Contains(ch.UnstagedPatch, "+three") || strings.Contains(ch.UnstagedPatch, "+TWO") || !strings.Contains(ch.UnstagedPatch, "+untracked") {
		t.Fatalf("unstaged patch:\n%s", ch.UnstagedPatch)
	}
	if len(ch.Files) != 4 {
		t.Fatalf("all files since the base = %s", pathsOf(ch.Files))
	}
}

func TestStageAndUnstageTakeLiteralPaths(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)
	write(t, filepath.Join(repo, "x*.txt"), "star\n")
	write(t, filepath.Join(repo, "xa.txt"), "plain\n")
	if err := g.Stage(ctx, repo, []string{"x*.txt"}); err != nil {
		t.Fatal(err)
	}
	ch, _ := g.Changes(ctx, repo, "")
	if got := pathsOf(ch.Staged); got != "x*.txt:added" {
		t.Fatalf("a glob staged more than its file: %s", got)
	}
	if err := g.Unstage(ctx, repo, []string{"x*.txt"}); err != nil {
		t.Fatal(err)
	}
	ch, _ = g.Changes(ctx, repo, "")
	if len(ch.Staged) != 0 || !strings.Contains(pathsOf(ch.Unstaged), "x*.txt:untracked") {
		t.Fatalf("after unstaging: staged %s, unstaged %s", pathsOf(ch.Staged), pathsOf(ch.Unstaged))
	}
	for _, bad := range [][]string{{"../outside"}, {".git/config"}, {"/etc/passwd"}, nil} {
		if err := g.Stage(ctx, repo, bad); err == nil {
			t.Errorf("staged %q", bad)
		}
		if err := g.Unstage(ctx, repo, bad); err == nil {
			t.Errorf("unstaged %q", bad)
		}
	}
}

func TestUnstageWorksBeforeTheFirstCommit(t *testing.T) {
	g := testGit(t)
	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	write(t, filepath.Join(repo, "first.txt"), "hi\n")
	ctx := ctxT(t)
	if err := g.Stage(ctx, repo, []string{"first.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := g.Unstage(ctx, repo, []string{"first.txt"}); err != nil {
		t.Fatal(err)
	}
	out, err := g.run(ctx, repo, "diff", "--cached", "--name-only")
	if err != nil || strings.TrimSpace(out) != "" {
		t.Fatalf("still staged: %q %v", out, err)
	}
}

func TestCommitAllCommitsOnlyWhatIsStaged(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)
	authored(t, g, repo)
	write(t, filepath.Join(repo, "a.txt"), "staged\n")
	write(t, filepath.Join(repo, "c.txt"), "left out\n")
	if err := g.Stage(ctx, repo, []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.CommitAll(ctx, repo, "only a"); err != nil {
		t.Fatal(err)
	}
	ch, _ := g.Changes(ctx, repo, "")
	if got := pathsOf(ch.Unstaged); got != "c.txt:untracked" || len(ch.Staged) != 0 {
		t.Fatalf("after a staged commit: staged %s, unstaged %s", pathsOf(ch.Staged), got)
	}
	if _, err := g.CommitAll(ctx, repo, "the rest"); err != nil {
		t.Fatal(err)
	}
	ch, _ = g.Changes(ctx, repo, "")
	if len(ch.Files) != 0 {
		t.Fatalf("nothing staged should commit everything: %s", pathsOf(ch.Files))
	}
}

func TestStagePatchAndUnstagePatchSingleHunk(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)
	authored(t, g, repo)

	// Build a file with enough unchanged lines between edits to produce two separate hunks.
	origLines := []string{
		"line 1", "line 2", "line 3", "line 4", "line 5",
		"line 6", "line 7", "line 8", "line 9", "line 10",
		"line 11", "line 12", "line 13", "line 14", "line 15",
	}
	write(t, filepath.Join(repo, "multi.txt"), strings.Join(origLines, "\n")+"\n")
	if err := g.Stage(ctx, repo, []string{"multi.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.CommitAll(ctx, repo, "add multi.txt"); err != nil {
		t.Fatal(err)
	}

	// Modify line 1 (hunk 1) and line 15 (hunk 2).
	modLines := append([]string(nil), origLines...)
	modLines[0] = "LINE 1 EDITED"
	modLines[14] = "LINE 15 EDITED"
	write(t, filepath.Join(repo, "multi.txt"), strings.Join(modLines, "\n")+"\n")

	ch, err := g.Changes(ctx, repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ch.UnstagedPatch, "+LINE 1 EDITED") || !strings.Contains(ch.UnstagedPatch, "+LINE 15 EDITED") {
		t.Fatalf("expected both hunks unstaged:\n%s", ch.UnstagedPatch)
	}

	// Extract only hunk 1 as a standalone patch.
	hunk1 := "diff --git a/multi.txt b/multi.txt\n" +
		"--- a/multi.txt\n" +
		"+++ b/multi.txt\n" +
		"@@ -1,4 +1,4 @@\n" +
		"-line 1\n" +
		"+LINE 1 EDITED\n" +
		" line 2\n" +
		" line 3\n" +
		" line 4\n"

	// Stage hunk 1 only.
	if err := g.StagePatch(ctx, repo, hunk1); err != nil {
		t.Fatalf("StagePatch: %v", err)
	}

	ch, err = g.Changes(ctx, repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ch.StagedPatch, "+LINE 1 EDITED") || strings.Contains(ch.StagedPatch, "+LINE 15 EDITED") {
		t.Fatalf("staged patch should contain only hunk 1:\n%s", ch.StagedPatch)
	}
	if strings.Contains(ch.UnstagedPatch, "+LINE 1 EDITED") || !strings.Contains(ch.UnstagedPatch, "+LINE 15 EDITED") {
		t.Fatalf("unstaged patch should contain only hunk 2:\n%s", ch.UnstagedPatch)
	}

	// Unstage hunk 1.
	if err := g.UnstagePatch(ctx, repo, hunk1); err != nil {
		t.Fatalf("UnstagePatch: %v", err)
	}

	ch, err = g.Changes(ctx, repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Staged) != 0 {
		t.Fatalf("expected nothing staged after UnstagePatch, got %s", pathsOf(ch.Staged))
	}
	if !strings.Contains(ch.UnstagedPatch, "+LINE 1 EDITED") || !strings.Contains(ch.UnstagedPatch, "+LINE 15 EDITED") {
		t.Fatalf("both hunks should remain in working tree unstaged:\n%s", ch.UnstagedPatch)
	}
}

func TestStagePatchRejectsUnsafeAndEmptyPatches(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)

	if err := g.StagePatch(ctx, repo, "   \n"); !errors.Is(err, ErrEmptyPatch) {
		t.Fatalf("empty StagePatch = %v, want ErrEmptyPatch", err)
	}
	if err := g.UnstagePatch(ctx, repo, ""); !errors.Is(err, ErrEmptyPatch) {
		t.Fatalf("empty UnstagePatch = %v, want ErrEmptyPatch", err)
	}

	badPatches := []string{
		"diff --git a/../outside b/../outside\n--- a/../outside\n+++ b/../outside\n@@ -1 +1 @@\n-a\n+b\n",
		"diff --git a/.git/config b/.git/config\n--- a/.git/config\n+++ b/.git/config\n@@ -1 +1 @@\n-a\n+b\n",
		"--- /etc/passwd\n+++ /etc/passwd\n@@ -1 +1 @@\n-a\n+b\n",
		"not a valid patch at all\n",
	}
	for _, bad := range badPatches {
		if err := g.StagePatch(ctx, repo, bad); !errors.Is(err, ErrBadPath) {
			t.Errorf("StagePatch(%q) = %v, want ErrBadPath", bad, err)
		}
		if err := g.UnstagePatch(ctx, repo, bad); !errors.Is(err, ErrBadPath) {
			t.Errorf("UnstagePatch(%q) = %v, want ErrBadPath", bad, err)
		}
	}
}
