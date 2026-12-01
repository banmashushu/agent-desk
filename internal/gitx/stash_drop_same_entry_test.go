package gitx

import (
	"errors"
	"path/filepath"
	"testing"
)

// Two clients pick the same stash entry and another git drops it first: the
// retry finds it gone, which must be a clean error, not a panic, and must not
// leave the private snapshot behind.
func TestReftableStashAnotherClientDropsTheSameEntry(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		for _, op := range []string{"drop", "pop"} {
			t.Run(format+"/"+op, func(t *testing.T) {
				g, repo := testGit(t), reftableStashRepo(t, format, "A", "B", "C")
				target := stashID(t, g, repo, "B")
				onStashDrop(t, "reftable-publish", func() {
					gitIn(t, repo, "stash", "drop", "stash@{1}")
				})
				var err error
				func() {
					defer func() {
						if r := recover(); r != nil {
							t.Fatalf("%s panicked: %v", op, r)
						}
					}()
					if op == "pop" {
						err = g.StashPop(ctxT(t), repo, target)
					} else {
						err = g.StashDrop(ctxT(t), repo, target)
					}
				}()
				if !errors.Is(err, ErrStashGone) {
					t.Errorf("err = %v, want ErrStashGone", err)
				}
				if op == "pop" {
					if !errors.Is(err, ErrStashAppliedNotDropped) {
						t.Errorf("err = %v, want ErrStashAppliedNotDropped too", err)
					}
					if text := readT(t, filepath.Join(repo, "a.txt")); text != "B\n" {
						t.Errorf("a.txt = %q, want the applied B", text)
					}
				}
				wantStashes(t, g, repo, "C", "A")
				wantHealthy(t, repo)
				left, _ := filepath.Glob(filepath.Join(repo, ".git", "agent-desk-stash-*"))
				if len(left) != 0 {
					t.Errorf("private snapshots left behind: %v", left)
				}
			})
		}
	}
}
