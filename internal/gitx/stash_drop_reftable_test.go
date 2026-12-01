package gitx

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var objectFormats = []string{"sha1", "sha256"}

// reftableStashRepo makes a reftable repository in the given object format
// whose stash list is, newest first, messages reversed, all pushed within
// one second, each stash holding a.txt reading its message.
func reftableStashRepo(t *testing.T, format string, messages ...string) string {
	t.Helper()
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q", "-b", "main", "--ref-format=reftable", "--object-format="+format)
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("git cannot make a %s reftable repository: %v %s", format, err, out)
	}
	write(t, filepath.Join(repo, "a.txt"), "base\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "base")
	stamp := "@" + strconv.FormatInt(time.Now().Unix()-60, 10) + " +0000"
	for _, m := range messages {
		write(t, filepath.Join(repo, "a.txt"), m+"\n")
		cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "stash", "push", "-m", m)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "HOME="+repo, "GIT_COMMITTER_DATE="+stamp)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stash push %s: %v %s", m, err, out)
		}
	}
	return repo
}

func refStash(t *testing.T, g Git, repo string) string {
	t.Helper()
	out, err := g.run(ctxT(t), repo, "rev-parse", "refs/stash")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func gitOut(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "HOME="+repo)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// reftableFiles is the reftable directory's manifest and file names.
func reftableFiles(t *testing.T, repo string) (string, []string) {
	t.Helper()
	dir := filepath.Join(repo, ".git", "reftable")
	manifest, err := os.ReadFile(filepath.Join(dir, "tables.list"))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return string(manifest), names
}

// wantHealthy checks git finds nothing wrong with the refs or objects and
// that no snapshot is left behind.
func wantHealthy(t *testing.T, repo string) {
	t.Helper()
	gitOut(t, repo, "refs", "verify")
	gitOut(t, repo, "fsck", "--no-dangling")
	left, _ := filepath.Glob(filepath.Join(repo, ".git", "agent-desk-stash-*"))
	if len(left) > 0 {
		t.Fatalf("snapshots left behind: %v", left)
	}
}

// TestReftableStaleSnapshotRefusedThenRetried: same-second C, B, A; A is
// dropped in a snapshot, then another client pushes D and makes a branch
// before it is published: publishing is refused with nothing written; a
// retry leaves D, C, B, the branch kept, and `git stash pop` applies D.
func TestReftableStaleSnapshotRefusedThenRetried(t *testing.T) {
	for _, format := range objectFormats {
		t.Run(format, func(t *testing.T) {
			g, repo := testGit(t), reftableStashRepo(t, format, "A", "B", "C")
			ctx := ctxT(t)
			common, err := g.commonDir(ctx, repo)
			if err != nil {
				t.Fatal(err)
			}
			a := stashID(t, g, repo, "A")
			head := gitOut(t, repo, "rev-parse", "HEAD")
			c, err := g.stageReftableDrop(ctx, repo, common, a)
			if err != nil {
				t.Fatalf("stage: %v", err)
			}
			if err := pushStash(repo, "D"); err != nil {
				t.Fatal(err)
			}
			gitIn(t, repo, "branch", "independent")
			manifest, files := reftableFiles(t, repo)
			ok, err := c.publish(ctx)
			c.cleanup()
			if ok || err != nil {
				t.Fatalf("stale publish = %t, %v; want refused", ok, err)
			}
			if m, f := reftableFiles(t, repo); m != manifest || !slices.Equal(f, files) {
				t.Fatalf("a refused publish wrote: manifest %q -> %q, files %v -> %v", manifest, m, files, f)
			}
			wantStashes(t, g, repo, "D", "C", "B", "A")

			if err := g.StashDrop(ctx, repo, a); err != nil {
				t.Fatalf("retry: %v", err)
			}
			left := wantStashes(t, g, repo, "D", "C", "B")
			if tip := refStash(t, g, repo); tip != left[0].ID() {
				t.Fatalf("refs/stash = %s, want D %s", tip, left[0].ID())
			}
			if got := gitOut(t, repo, "rev-parse", "refs/heads/independent"); got != head {
				t.Fatalf("branch independent = %s, want %s", got, head)
			}
			wantHealthy(t, repo)
			gitIn(t, repo, "stash", "pop")
			if got := readT(t, filepath.Join(repo, "a.txt")); got != "D\n" {
				t.Fatalf("git stash pop applied %q, want D", got)
			}
			wantStashes(t, g, repo, "C", "B")
		})
	}
}

// TestReftableStashDropOtherWritersMeanwhile: between the snapshot and
// publishing, another client pushes a stash, drops an older one, or moves
// an unrelated ref: each is kept, and only the chosen entry goes.
func TestReftableStashDropOtherWritersMeanwhile(t *testing.T) {
	for _, format := range objectFormats {
		for _, tc := range []struct {
			name, drop string
			meanwhile  func(t *testing.T, repo string)
			left       []string
		}{
			{"push and branch", "A", func(t *testing.T, repo string) {
				if err := pushStash(repo, "D"); err != nil {
					t.Error(err)
				}
				gitIn(t, repo, "branch", "independent")
			}, []string{"D", "C", "B"}},
			{"older entry dropped", "B", func(t *testing.T, repo string) {
				gitIn(t, repo, "stash", "drop", "stash@{2}")
			}, []string{"C"}},
			{"unrelated ref moved", "B", func(t *testing.T, repo string) {
				gitIn(t, repo, "update-ref", "refs/heads/side", "HEAD")
			}, []string{"C", "A"}},
		} {
			t.Run(format+"/"+tc.name, func(t *testing.T) {
				g, repo := testGit(t), reftableStashRepo(t, format, "A", "B", "C")
				id := stashID(t, g, repo, tc.drop)
				onStashDrop(t, "reftable-publish", func() { tc.meanwhile(t, repo) })
				if err := g.StashDrop(ctxT(t), repo, id); err != nil {
					t.Fatalf("StashDrop: %v", err)
				}
				left := wantStashes(t, g, repo, tc.left...)
				if tip := refStash(t, g, repo); tip != left[0].ID() {
					t.Fatalf("refs/stash = %s, want %s", tip, left[0].ID())
				}
				if tc.name == "unrelated ref moved" {
					gitOut(t, repo, "rev-parse", "--verify", "refs/heads/side")
				}
				wantHealthy(t, repo)
			})
		}
	}
}

// TestReftableStashDropUncontended drops, from same-second C, B, A, the
// oldest, then the newest, then the last entry.
func TestReftableStashDropUncontended(t *testing.T) {
	for _, format := range objectFormats {
		t.Run(format, func(t *testing.T) {
			g, repo := testGit(t), reftableStashRepo(t, format, "A", "B", "C", "E")
			ctx := ctxT(t)
			if err := g.StashDrop(ctx, repo, stashID(t, g, repo, "A")); err != nil {
				t.Fatalf("drop oldest: %v", err)
			}
			wantStashes(t, g, repo, "E", "C", "B")
			if err := g.StashDrop(ctx, repo, stashID(t, g, repo, "E")); err != nil {
				t.Fatalf("drop newest: %v", err)
			}
			left := wantStashes(t, g, repo, "C", "B")
			if tip := refStash(t, g, repo); tip != left[0].ID() {
				t.Fatalf("refs/stash = %s, want C %s", tip, left[0].ID())
			}
			if err := g.StashDrop(ctx, repo, stashID(t, g, repo, "B")); err != nil {
				t.Fatalf("drop middle: %v", err)
			}
			if err := g.StashDrop(ctx, repo, stashID(t, g, repo, "C")); err != nil {
				t.Fatalf("drop last: %v", err)
			}
			wantStashes(t, g, repo)
			if _, err := g.run(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/stash"); err == nil {
				t.Fatal("refs/stash still there after its last entry went")
			}
			wantHealthy(t, repo)
		})
	}
}

// TestReftableStashPop pops the oldest of same-second C, B, A while an
// unrelated branch is made before publishing: A is applied, only A goes.
func TestReftableStashPop(t *testing.T) {
	for _, format := range objectFormats {
		t.Run(format, func(t *testing.T) {
			g, repo := testGit(t), reftableStashRepo(t, format, "A", "B", "C")
			onStashDrop(t, "reftable-publish", func() { gitIn(t, repo, "branch", "independent") })
			if err := g.StashPop(ctxT(t), repo, stashID(t, g, repo, "A")); err != nil {
				t.Fatalf("StashPop: %v", err)
			}
			if got := readT(t, filepath.Join(repo, "a.txt")); got != "A\n" {
				t.Fatalf("a.txt = %q, want the popped A", got)
			}
			wantStashes(t, g, repo, "C", "B")
			gitOut(t, repo, "rev-parse", "--verify", "refs/heads/independent")
			wantHealthy(t, repo)
		})
	}
}

// TestReftableStashDropLockHeld: another git process holds tables.list.lock
// throughout: the drop gives up with nothing written, and once the lock is
// gone a retry drops the stash.
func TestReftableStashDropLockHeld(t *testing.T) {
	g, repo := testGit(t), reftableStashRepo(t, "sha1", "A", "B", "C")
	lock := filepath.Join(repo, ".git", "reftable", "tables.list.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	manifest, files := reftableFiles(t, repo)
	a := stashID(t, g, repo, "A")
	if err := g.StashDrop(ctxT(t), repo, a); err == nil {
		t.Fatal("StashDrop succeeded with the refs locked")
	}
	if m, f := reftableFiles(t, repo); m != manifest || !slices.Equal(f, files) {
		t.Fatalf("a refused drop wrote: %q -> %q, %v -> %v", manifest, m, files, f)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := g.StashDrop(ctxT(t), repo, a); err != nil {
		t.Fatalf("retry: %v", err)
	}
	wantStashes(t, g, repo, "C", "B")
	wantHealthy(t, repo)
}

// TestManifestNames reads a tables.list.
func TestManifestNames(t *testing.T) {
	got, err := manifestNames([]byte("0x01-0x02-abc.ref\n0x03-0x03-def.log\n"))
	if err != nil || !slices.Equal(got, []string{"0x01-0x02-abc.ref", "0x03-0x03-def.log"}) {
		t.Fatalf("names = %v, %v", got, err)
	}
	if got, err := manifestNames(nil); err != nil || len(got) != 0 {
		t.Fatalf("empty = %v, %v", got, err)
	}
	for _, bad := range []string{"../x.ref\n", "x.txt\n", "a/b.ref\n", "\n"} {
		if _, err := manifestNames([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// TestReftableStashDropPublishFails: the new manifest cannot be put in
// place: the tables linked in for it are taken out again, nothing changes,
// and a retry drops the stash.
func TestReftableStashDropPublishFails(t *testing.T) {
	g, repo := testGit(t), reftableStashRepo(t, "sha1", "A", "B", "C")
	manifest, files := reftableFiles(t, repo)
	rename = func(from, to string) error {
		if filepath.Base(to) == "tables.list" {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: os.ErrPermission}
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { rename = os.Rename })
	a := stashID(t, g, repo, "A")
	if err := g.StashDrop(ctxT(t), repo, a); err == nil {
		t.Fatal("StashDrop succeeded though its manifest could not be published")
	}
	if m, f := reftableFiles(t, repo); m != manifest || !slices.Equal(f, files) {
		t.Fatalf("a failed publish wrote: %q -> %q, %v -> %v", manifest, m, files, f)
	}
	wantStashes(t, g, repo, "C", "B", "A")
	rename = os.Rename
	if err := g.StashDrop(ctxT(t), repo, a); err != nil {
		t.Fatalf("retry: %v", err)
	}
	wantStashes(t, g, repo, "C", "B")
	wantHealthy(t, repo)
}
