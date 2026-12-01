package gitx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stashRepo makes a repository whose stash list is, newest first, the
// given messages reversed: each stash holds a.txt reading its message.
func stashRepo(t *testing.T, messages ...string) string {
	t.Helper()
	repo := newRepo(t)
	for _, m := range messages {
		write(t, filepath.Join(repo, "a.txt"), m+"\n")
		gitIn(t, repo, "stash", "push", "-m", m)
	}
	return repo
}

// onStashDrop runs f once when dropStash reaches stage.
func onStashDrop(t *testing.T, stage string, f func()) {
	t.Helper()
	done := false
	stashDropHook = func(s string) {
		if s == stage && !done {
			done = true
			f()
		}
	}
	t.Cleanup(func() { stashDropHook = nil })
}

// pushStash pushes a stash of a.txt reading msg, as another git client
// would, outside the test goroutine.
func pushStash(repo, msg string) error {
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte(msg+"\n"), 0o644); err != nil {
		return err
	}
	cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "stash", "push", "-m", msg)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "HOME="+repo)
	if out, err := cmd.CombinedOutput(); err != nil {
		return &failure{cmd: "stash push", msg: strings.TrimSpace(string(out))}
	}
	return nil
}

// wantStashes checks the stash list, newest first, by message.
func wantStashes(t *testing.T, g Git, repo string, want ...string) []StashEntry {
	t.Helper()
	got := g.listStashes(ctxT(t), repo)
	var msgs []string
	for _, s := range got {
		msgs = append(msgs, strings.TrimPrefix(s.Message, "On main: "))
	}
	if strings.Join(msgs, ",") != strings.Join(want, ",") {
		t.Fatalf("stash list = %q, want %q", msgs, want)
	}
	return got
}

func stashID(t *testing.T, g Git, repo, msg string) string {
	t.Helper()
	for _, s := range g.listStashes(ctxT(t), repo) {
		if s.Message == "On main: "+msg {
			return s.ID()
		}
	}
	t.Fatalf("no stash %q", msg)
	return ""
}

// TestStashDropKeepsOrderWithConcurrentPush: with C, B, A listed, A is
// dropped while another git client pushes D after the list was read: the
// list is D, C, B, and a plain `git stash pop` takes D.
func TestStashDropKeepsOrderWithConcurrentPush(t *testing.T) {
	g, repo := testGit(t), stashRepo(t, "A", "B", "C")
	a := stashID(t, g, repo, "A")
	onStashDrop(t, "locking", func() {
		if err := pushStash(repo, "D"); err != nil {
			t.Error(err)
		}
	})
	if err := g.StashDrop(ctxT(t), repo, a); err != nil {
		t.Fatalf("StashDrop: %v", err)
	}
	wantStashes(t, g, repo, "D", "C", "B")
	gitIn(t, repo, "stash", "pop")
	if got := readT(t, filepath.Join(repo, "a.txt")); got != "D\n" {
		t.Fatalf("git stash pop applied %q, want D", got)
	}
	wantStashes(t, g, repo, "C", "B")
}

// TestStashDropWaitsForPushHoldingLock: a push started while refs/stash is
// locked waits for the drop, and lands on top of what the drop left.
func TestStashDropWaitsForPushHoldingLock(t *testing.T) {
	g, repo := testGit(t), stashRepo(t, "A", "B", "C")
	b := stashID(t, g, repo, "B")
	pushed := make(chan error, 1)
	onStashDrop(t, "locked", func() {
		go func() { pushed <- pushStash(repo, "D") }()
		time.Sleep(30 * time.Millisecond) // the push is now waiting on the lock
	})
	if err := g.StashDrop(ctxT(t), repo, b); err != nil {
		t.Fatalf("StashDrop: %v", err)
	}
	if err := <-pushed; err != nil {
		t.Fatalf("concurrent push: %v", err)
	}
	wantStashes(t, g, repo, "D", "C", "A")
	gitIn(t, repo, "stash", "pop")
	if got := readT(t, filepath.Join(repo, "a.txt")); got != "D\n" {
		t.Fatalf("git stash pop applied %q, want D", got)
	}
}

// TestStashPopKeepsOrderWithConcurrentPush is the pop variant: D is pushed
// after the list was read (a push during the pop itself would stash the
// changes just applied, as it would with git's own pop): A's changes are
// applied and only A leaves the list.
func TestStashPopKeepsOrderWithConcurrentPush(t *testing.T) {
	g, repo := testGit(t), stashRepo(t, "A", "B", "C")
	a := stashID(t, g, repo, "A")
	if err := pushStash(repo, "D"); err != nil {
		t.Fatal(err)
	}
	if err := g.StashPop(ctxT(t), repo, a); err != nil {
		t.Fatalf("StashPop: %v", err)
	}
	if got := readT(t, filepath.Join(repo, "a.txt")); got != "A\n" {
		t.Fatalf("a.txt = %q, want the popped A", got)
	}
	wantStashes(t, g, repo, "D", "C", "B")
}

// TestStashDropNewestMovesRef drops the newest entry: refs/stash then names
// the one before it, which git stash pop takes.
func TestStashDropNewestMovesRef(t *testing.T) {
	g, repo := testGit(t), stashRepo(t, "A", "B", "C")
	if err := g.StashDrop(ctxT(t), repo, stashID(t, g, repo, "C")); err != nil {
		t.Fatalf("StashDrop: %v", err)
	}
	wantStashes(t, g, repo, "B", "A")
	gitIn(t, repo, "stash", "pop")
	if got := readT(t, filepath.Join(repo, "a.txt")); got != "B\n" {
		t.Fatalf("git stash pop applied %q, want B", got)
	}
	wantStashes(t, g, repo, "A")
}

// TestStashDropOnlyEntry drops the only stash, and again when a push lands
// between finding it alone and deleting refs/stash: the push is kept.
func TestStashDropOnlyEntry(t *testing.T) {
	g, repo := testGit(t), stashRepo(t, "A")
	if err := g.StashDrop(ctxT(t), repo, stashID(t, g, repo, "A")); err != nil {
		t.Fatalf("StashDrop: %v", err)
	}
	wantStashes(t, g, repo)

	gitIn(t, repo, "pack-refs", "--all") // refs/stash packed must go too
	write(t, filepath.Join(repo, "a.txt"), "A\n")
	gitIn(t, repo, "stash", "push", "-m", "A")
	gitIn(t, repo, "pack-refs", "--all")
	onStashDrop(t, "deleting", func() {
		if err := pushStash(repo, "D"); err != nil {
			t.Error(err)
		}
	})
	if err := g.StashDrop(ctxT(t), repo, stashID(t, g, repo, "A")); err != nil {
		t.Fatalf("StashDrop: %v", err)
	}
	wantStashes(t, g, repo, "D")
}

// TestStashDropGone refuses a stash no longer listed.
func TestStashDropGone(t *testing.T) {
	g, repo := testGit(t), stashRepo(t, "A", "B")
	a := stashID(t, g, repo, "A")
	gitIn(t, repo, "stash", "drop", "stash@{1}")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	common, err := g.commonDir(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dropStashLocked(ctx, common, a); err != ErrStashGone {
		t.Fatalf("err = %v, want ErrStashGone", err)
	}
	if _, err := os.Stat(filepath.Join(common, "refs", "stash.lock")); !os.IsNotExist(err) {
		t.Fatalf("lock left behind: %v", err)
	}
}
