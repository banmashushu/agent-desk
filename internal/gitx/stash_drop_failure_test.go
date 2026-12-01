package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// renameTarget names a rename's target as "logs/refs/stash" or
// "refs/stash" (or "").
func renameTarget(to string) string {
	switch {
	case strings.HasSuffix(to, filepath.Join("logs", "refs", "stash")):
		return "logs/refs/stash"
	case strings.HasSuffix(to, filepath.Join("refs", "stash")):
		return "refs/stash"
	}
	return ""
}

// failRenames makes the given renames fail: fails[target] is how many of
// the renames onto that target (see renameTarget) fail.
func failRenames(t *testing.T, fails map[string]int) {
	t.Helper()
	rename = func(from, to string) error {
		if k := renameTarget(to); fails[k] > 0 {
			fails[k]--
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: os.ErrPermission}
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { rename = os.Rename })
}

// wantConsistentStashes checks the stash list by message, that refs/stash
// names its newest entry, and that no lock is left behind.
func wantConsistentStashes(t *testing.T, g Git, repo, common string, want ...string) {
	t.Helper()
	got := wantStashes(t, g, repo, want...)
	if tip := refStash(t, g, repo); len(got) > 0 && tip != got[0].ID() {
		t.Fatalf("refs/stash = %s but the stash list starts with %s", tip, got[0].ID())
	}
	for _, l := range []string{"refs/stash.lock", "logs/refs/stash.lock"} {
		if _, err := os.Stat(filepath.Join(common, l)); !os.IsNotExist(err) {
			t.Fatalf("%s left behind (%v)", l, err)
		}
	}
}

// TestStashDropWriteFailuresChangeNothing makes each write of a drop fail
// in turn: every failure leaves C, B, A with refs/stash and its reflog
// agreeing, and a retry then drops the entry.
func TestStashDropWriteFailuresChangeNothing(t *testing.T) {
	for _, tc := range []struct {
		name, drop string
		fails      map[string]int
		left       []string
	}{
		{"newest, reflog not replaced", "C", map[string]int{"logs/refs/stash": 1}, []string{"B", "A"}},
		{"newest, ref not replaced", "C", map[string]int{"refs/stash": 1}, []string{"B", "A"}},
		{"middle, reflog not replaced", "B", map[string]int{"logs/refs/stash": 1}, []string{"C", "A"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, repo := testGit(t), stashRepo(t, "A", "B", "C")
			common, err := g.commonDir(ctxT(t), repo)
			if err != nil {
				t.Fatal(err)
			}
			id := stashID(t, g, repo, tc.drop)
			failRenames(t, tc.fails)
			if err := g.StashDrop(ctxT(t), repo, id); err == nil {
				t.Fatal("StashDrop succeeded though a write failed")
			}
			wantConsistentStashes(t, g, repo, common, "C", "B", "A")
			if err := g.StashDrop(ctxT(t), repo, id); err != nil {
				t.Fatalf("retry: %v", err)
			}
			wantConsistentStashes(t, g, repo, common, tc.left...)
		})
	}
}

// TestStashDropReflogNotWritable: the new reflog cannot be written at all
// (its directory is read-only): nothing changes.
func TestStashDropReflogNotWritable(t *testing.T) {
	g, repo := testGit(t), stashRepo(t, "A", "B", "C")
	common, err := g.commonDir(ctxT(t), repo)
	if err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(common, "logs", "refs")
	onStashDrop(t, "locked", func() {
		if err := os.Chmod(logs, 0o555); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() { _ = os.Chmod(logs, 0o755) })
	if err := g.StashDrop(ctxT(t), repo, stashID(t, g, repo, "C")); err == nil {
		t.Fatal("StashDrop succeeded with its reflog not writable")
	}
	if err := os.Chmod(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	wantConsistentStashes(t, g, repo, common, "C", "B", "A")
}

// TestStashDropRefDirNotWritable: refs/ turns read-only once refs/stash is
// locked, so the newest entry's ref cannot be replaced: the reflog is put
// back, and refs/stash and the stash list still agree on C, B, A. (The
// lock itself cannot be removed from a read-only directory, as with git.)
func TestStashDropRefDirNotWritable(t *testing.T) {
	g, repo := testGit(t), stashRepo(t, "A", "B", "C")
	common, err := g.commonDir(ctxT(t), repo)
	if err != nil {
		t.Fatal(err)
	}
	refs := filepath.Join(common, "refs")
	onStashDrop(t, "locked", func() {
		if err := os.Chmod(refs, 0o555); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() { _ = os.Chmod(refs, 0o755) })
	c := stashID(t, g, repo, "C")
	if err := g.StashDrop(ctxT(t), repo, c); err == nil {
		t.Fatal("StashDrop succeeded with refs/ read-only")
	}
	if err := os.Chmod(refs, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(common, "refs", "stash.lock"))
	wantConsistentStashes(t, g, repo, common, "C", "B", "A")
	stashDropHook = nil
	if err := g.StashDrop(ctxT(t), repo, c); err != nil {
		t.Fatalf("retry: %v", err)
	}
	wantConsistentStashes(t, g, repo, common, "B", "A")
}

// TestStashDropCannotPutReflogBack: the ref cannot be replaced and then the
// reflog cannot be put back either: the error says the two disagree.
func TestStashDropCannotPutReflogBack(t *testing.T) {
	g, repo := testGit(t), stashRepo(t, "A", "B", "C")
	// The reflog goes in place, the ref does not, and the reflog cannot be
	// put back.
	logRenames := 0
	rename = func(from, to string) error {
		switch renameTarget(to) {
		case "refs/stash":
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: os.ErrPermission}
		case "logs/refs/stash":
			if logRenames++; logRenames > 1 {
				return &os.LinkError{Op: "rename", Old: from, New: to, Err: os.ErrPermission}
			}
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { rename = os.Rename })
	err := g.StashDrop(ctxT(t), repo, stashID(t, g, repo, "C"))
	if err == nil || !strings.Contains(err.Error(), "could not be put back") || errors.Is(err, ErrStashGone) {
		t.Fatalf("err = %v, want it to say the reflog could not be put back", err)
	}
}
