package gitx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupCheckedRepo(t *testing.T) (Git, string) {
	t.Helper()
	g := testGit(t)
	repo := newRepo(t)
	ctx := ctxT(t)
	if _, err := g.run(ctx, repo, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.email", "test@example.invalid"); err != nil {
		t.Fatal(err)
	}
	return g, repo
}

func TestRevertPatchRevertsStagedHunkFromIndexAndWorktree(t *testing.T) {
	ctx := ctxT(t)
	g, repo := setupCheckedRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "anchor.txt"), []byte("anchor\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "anchor.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-m", "base"); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(repo, "anchor.txt"), []byte("staged change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "anchor.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "keep.txt"); err != nil {
		t.Fatal(err)
	}

	patch := "diff --git a/anchor.txt b/anchor.txt\n--- a/anchor.txt\n+++ b/anchor.txt\n@@ -1 +1 @@\n-anchor\n+staged change\n"
	if err := g.RevertPatch(ctx, repo, patch); err != nil {
		t.Fatalf("RevertPatch: %v", err)
	}
	if _, err := g.CommitAll(ctx, repo, "commit keep only"); err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	got, err := g.run(ctx, repo, "show", "HEAD:anchor.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got != "anchor\n" {
		t.Fatalf("HEAD:anchor.txt = %q, want %q", got, "anchor\n")
	}
}

func TestChangesListsAllUntrackedBeyond200AndMarksTruncated(t *testing.T) {
	ctx := ctxT(t)
	g, repo := setupCheckedRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "anchor.txt"), []byte("anchor\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "anchor.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-m", "base"); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 205; i++ {
		if err := os.WriteFile(filepath.Join(repo, fmt.Sprintf("draft-%03d.txt", i)), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ch, err := g.Changes(ctx, repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Files) != 205 {
		t.Fatalf("len(Files) = %d, want 205", len(ch.Files))
	}
	if !ch.Truncated {
		t.Fatal("expected Truncated=true when untracked count exceeds maxUntracked")
	}
}

func TestMergeCheckedRejectsLateFilesAddedAfterPreview(t *testing.T) {
	ctx := ctxT(t)
	g, repo := setupCheckedRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "anchor.txt"), []byte("anchor\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "anchor.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-m", "base"); err != nil {
		t.Fatal(err)
	}

	wt := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "wt")}
	child, err := wt.Create(ctx, repo, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child.Path, "anchor.txt"), []byte("previewed change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	preview, err := g.Changes(ctx, child.Path, child.Base)
	if err != nil {
		t.Fatal(err)
	}

	// Mutate child worktree after preview was generated.
	if err := os.WriteFile(filepath.Join(child.Path, "late.txt"), []byte("never previewed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.MergeChecked(ctx, child, repo, preview); !errors.Is(err, ErrMergePreviewStale) {
		t.Fatalf("MergeChecked after late file = %v, want ErrMergePreviewStale", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "late.txt")); !os.IsNotExist(err) {
		t.Fatalf("late.txt should not have been merged into parent: %v", err)
	}

	// Refresh preview and confirm merge succeeds cleanly.
	refreshed, err := g.Changes(ctx, child.Path, child.Base)
	if err != nil {
		t.Fatal(err)
	}
	n, err := wt.MergeChecked(ctx, child, repo, refreshed)
	if err != nil || n != 2 {
		t.Fatalf("MergeChecked with refreshed preview = %d, %v", n, err)
	}
}

func TestRevertPatchStagedHunkWithIndependentUnstagedHunkInSameFile(t *testing.T) {
	ctx := ctxT(t)
	g, repo := setupCheckedRepo(t)
	var base strings.Builder
	for i := 1; i <= 24; i++ {
		fmt.Fprintf(&base, "line-%02d\n", i)
	}
	if err := os.WriteFile(filepath.Join(repo, "anchor.txt"), []byte(base.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "anchor.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-m", "base"); err != nil {
		t.Fatal(err)
	}

	staged := strings.Replace(base.String(), "line-01", "staged-01", 1)
	if err := os.WriteFile(filepath.Join(repo, "anchor.txt"), []byte(staged), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "anchor.txt"); err != nil {
		t.Fatal(err)
	}
	both := strings.Replace(staged, "line-24", "unstaged-24", 1)
	if err := os.WriteFile(filepath.Join(repo, "anchor.txt"), []byte(both), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "keep.txt"); err != nil {
		t.Fatal(err)
	}

	hunk1 := "diff --git a/anchor.txt b/anchor.txt\n--- a/anchor.txt\n+++ b/anchor.txt\n@@ -1,4 +1,4 @@\n-line-01\n+staged-01\n line-02\n line-03\n line-04\n"
	if err := g.RevertPatch(ctx, repo, hunk1); err != nil {
		t.Fatalf("RevertPatch: %v", err)
	}
	idx, err := g.run(ctx, repo, "show", ":anchor.txt")
	if err != nil {
		t.Fatal(err)
	}
	if idx != base.String() {
		t.Fatalf("index was not reverted cleanly")
	}
	disk, err := os.ReadFile(filepath.Join(repo, "anchor.txt"))
	if err != nil {
		t.Fatal(err)
	}
	wantDisk := strings.Replace(base.String(), "line-24", "unstaged-24", 1)
	if string(disk) != wantDisk {
		t.Fatalf("disk did not preserve independent unstaged hunk")
	}
	if _, err := g.CommitAll(ctx, repo, "commit keep only"); err != nil {
		t.Fatal(err)
	}
	head, err := g.run(ctx, repo, "show", "HEAD:anchor.txt")
	if err != nil {
		t.Fatal(err)
	}
	if head != base.String() {
		t.Fatalf("HEAD:anchor.txt still contained reverted staged hunk")
	}
}

func TestMergeCheckedDetectsLargeTruncatedAndBinaryEdits(t *testing.T) {
	ctx := ctxT(t)
	g, repo := setupCheckedRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "anchor.txt"), []byte("anchor\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "anchor.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-m", "base"); err != nil {
		t.Fatal(err)
	}

	wt := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "wt")}
	child, err := wt.Create(ctx, repo, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child.Path, "anchor.txt"), []byte(strings.Repeat("x", 530000)+"SHOWN\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child.Path, "asset.bin"), []byte("\x00SHOWN"), 0o644); err != nil {
		t.Fatal(err)
	}
	preview, err := g.Changes(ctx, child.Path, child.Base)
	if err != nil {
		t.Fatal(err)
	}
	// Mutate binary file and tail of >512KiB tracked file.
	if err := os.WriteFile(filepath.Join(child.Path, "anchor.txt"), []byte(strings.Repeat("x", 530000)+"ALTER\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child.Path, "asset.bin"), []byte("\x00ALTER"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.MergeChecked(ctx, child, repo, preview); !errors.Is(err, ErrMergePreviewStale) {
		t.Fatalf("MergeChecked = %v, want ErrMergePreviewStale", err)
	}
}

func TestUntrackedNoTrailingNewlineRevertsCleanly(t *testing.T) {
	ctx := ctxT(t)
	g, repo := setupCheckedRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "anchor.txt"), []byte("anchor\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "anchor.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-m", "base"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "note.txt"), []byte("no final newline"), 0o644); err != nil {
		t.Fatal(err)
	}
	ch, err := g.Changes(ctx, repo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.RevertPatch(ctx, repo, ch.Patch); err != nil {
		t.Fatalf("RevertPatch on no-newline untracked file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "note.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected note.txt removed, err=%v", err)
	}
}
