package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitTreeOpsCherryPickRevertResetRebaseAndStash(t *testing.T) {
	g := testGit(t)
	repo := newRepo(t)
	ctx := ctxT(t)
	if _, err := g.run(ctx, repo, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("base.txt", "v1\n")
	baseSHA, err := g.CommitAll(ctx, repo, "base")
	if err != nil {
		t.Fatal(err)
	}
	baseBranch, _, _, _ := g.CurrentBranch(ctx, repo)

	// Create branch from baseSHA, add a commit to cherry-pick.
	if err := g.CreateBranchAt(ctx, repo, "feat/cp", baseSHA); err != nil {
		t.Fatalf("CreateBranchAt: %v", err)
	}
	write("picked.txt", "hello\n")
	cpSHA, err := g.CommitAll(ctx, repo, "add picked")
	if err != nil {
		t.Fatal(err)
	}

	// Switch back to baseBranch and cherry-pick cpSHA.
	if err := g.SwitchBranch(ctx, repo, baseBranch); err != nil {
		t.Fatal(err)
	}
	if err := g.CherryPick(ctx, repo, cpSHA); err != nil {
		t.Fatalf("CherryPick: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "picked.txt")); err != nil {
		t.Fatalf("picked.txt missing after cherry-pick: %v", err)
	}

	// Revert the cherry-picked commit.
	headAfterCP, _ := g.run(ctx, repo, "rev-parse", "--short", "HEAD")
	if err := g.RevertCommit(ctx, repo, stringTrim(headAfterCP)); err != nil {
		t.Fatalf("RevertCommit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "picked.txt")); !os.IsNotExist(err) {
		t.Fatalf("picked.txt should be gone after revert")
	}

	// Soft reset back to baseSHA.
	if err := g.ResetToCommit(ctx, repo, baseSHA, ResetSoft); err != nil {
		t.Fatalf("ResetToCommit: %v", err)
	}

	// Force delete unmerged branch feat/cp.
	if err := g.ForceDeleteBranch(ctx, repo, "feat/cp"); err != nil {
		t.Fatalf("ForceDeleteBranch: %v", err)
	}

	// Stash list + apply + drop.
	write("base.txt", "stashed-edit\n")
	if _, err := g.SmartSwitchBranch(ctx, repo, baseBranch, false); err != nil {
		t.Fatal(err)
	}
	tree, err := g.LoadTree(ctx, repo, 20)
	if err != nil || len(tree.Stashes) != 1 {
		t.Fatalf("stashes = %+v, err=%v", tree.Stashes, err)
	}
	if err := g.StashApply(ctx, repo, tree.Stashes[0].ID()); err != nil {
		t.Fatalf("StashApply: %v", err)
	}
	if err := g.StashDrop(ctx, repo, tree.Stashes[0].ID()); err != nil {
		t.Fatalf("StashDrop: %v", err)
	}
	tree2, _ := g.LoadTree(ctx, repo, 20)
	if len(tree2.Stashes) != 0 {
		t.Fatalf("expected 0 stashes after drop, got %+v", tree2.Stashes)
	}
}

func stringTrim(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}

// TestStashOpsFollowTheListedEntry lists the stashes, pushes a new one (as a
// terminal would), then drops the entry first listed: that entry, not the
// new one now at its old index, goes; a vanished entry is refused.
func TestStashOpsFollowTheListedEntry(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)
	write(t, filepath.Join(repo, "a.txt"), "old stash\n")
	gitT(t, repo, "stash", "push", "-m", "old")
	tree, err := g.LoadTree(ctx, repo, 5)
	if err != nil || len(tree.Stashes) != 1 {
		t.Fatalf("stashes = %+v, err=%v", tree.Stashes, err)
	}
	old := tree.Stashes[0]
	if !shaRE.MatchString(old.SHA) {
		t.Fatalf("stash entry carries no SHA: %+v", old)
	}

	write(t, filepath.Join(repo, "a.txt"), "new stash\n")
	gitT(t, repo, "stash", "push", "-m", "new")

	if err := g.StashDrop(ctx, repo, old.ID()); err != nil {
		t.Fatalf("StashDrop: %v", err)
	}
	after, _ := g.LoadTree(ctx, repo, 5)
	if len(after.Stashes) != 1 || !strings.Contains(after.Stashes[0].Message, "new") {
		t.Fatalf("wrong stash dropped; left = %+v", after.Stashes)
	}

	for name, op := range map[string]func(context.Context, string, string) error{
		"drop": g.StashDrop, "pop": g.StashPop, "apply": g.StashApply,
	} {
		if err := op(ctx, repo, old.ID()); !errors.Is(err, ErrStashGone) {
			t.Fatalf("%s of a dropped stash: err = %v, want ErrStashGone", name, err)
		}
	}
	if err := g.StashDrop(ctx, repo, "stash@{0}"); !errors.Is(err, ErrBadStashRef) {
		t.Fatalf("positional ref accepted: %v", err)
	}
	left, _ := g.LoadTree(ctx, repo, 5)
	if len(left.Stashes) != 1 {
		t.Fatalf("stashes = %+v", left.Stashes)
	}
}
