package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// reftableDropTries bounds how many fresh snapshots dropStashReftable takes
// when the repository's refs keep changing under it.
const reftableDropTries = 5

// errStaleSnapshot is a reftable snapshot overtaken by another writer.
var errStaleSnapshot = errors.New("gitx: the refs changed since the snapshot")

// dropStashReftable drops the stash whose commit is sha from a reftable
// repository, leaving every other entry and every other ref as it is.
//
// git deletes a reftable reflog entry only by position, and a position read
// before git runs can be stale by the time it does. So git does the delete
// in a private snapshot no other client can see: a throwaway bare
// repository holding the very tables the repository's tables.list names
// (linked, as tables never change once written) and that manifest, with
// the repository's objects as its alternate. There the entry's position is
// exact; git appends tables recording the delete, and the result must have
// lost exactly that entry. Then, holding the repository's own
// tables.list.lock (taken without running git, as every reftable writer
// takes it), the manifest is compared with the one snapshotted: unchanged,
// the appended tables are linked in and the new manifest published, as a
// git writer would; changed, nothing is written and a fresh snapshot is
// taken. Base tables are locked in the snapshot so git cannot compact
// them there, so the new manifest only ever appends to the old.
func (g Git) dropStashReftable(ctx context.Context, root, common, sha string) error {
	for range reftableDropTries {
		c, err := g.stageReftableDrop(ctx, root, common, sha)
		if errors.Is(err, errStaleSnapshot) {
			continue
		}
		if err != nil {
			return err
		}
		hookStashDrop("reftable-publish")
		ok, err := c.publish(ctx)
		c.cleanup()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return fmt.Errorf("%w (nothing was changed)", ErrStashMoved)
}

// reftableDrop is a stash drop done in a private snapshot, ready to publish.
type reftableDrop struct {
	live    string // the repository's reftable directory
	private string // the snapshot repository
	base    []byte // the manifest snapshotted
	next    []byte // the manifest after the drop
	added   []string
}

func (c *reftableDrop) cleanup() { _ = os.RemoveAll(c.private) }

// stageReftableDrop drops sha in a private snapshot of common's reftable.
func (g Git) stageReftableDrop(ctx context.Context, root, common, sha string) (c *reftableDrop, err error) {
	format, err := g.run(ctx, root, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	live := filepath.Join(common, "reftable")
	base, err := os.ReadFile(filepath.Join(live, "tables.list"))
	if err != nil {
		return nil, err
	}
	baseNames, err := manifestNames(base)
	if err != nil {
		return nil, err
	}
	// Next to the repository, so its tables can be linked, not copied.
	private, err := os.MkdirTemp(common, "agent-desk-stash-")
	if err != nil {
		if private, err = os.MkdirTemp("", "agent-desk-stash-"); err != nil {
			return nil, err
		}
	}
	c = &reftableDrop{live: live, private: private, base: base}
	// Capture the candidate by value: an error return (`return nil, err`)
	// has already set the named result c to nil by the time this runs.
	defer func(allocated *reftableDrop) {
		if err != nil {
			allocated.cleanup()
		}
	}(c)
	pg := g.privateGit(private)
	if _, err := pg.run(ctx, private, "init", "--bare", "-q", "--template=", "--ref-format=reftable", "--object-format="+strings.TrimSpace(format), private); err != nil {
		return nil, err
	}
	store := filepath.Join(private, "reftable")
	if err := emptyDir(store); err != nil {
		return nil, err
	}
	for _, name := range baseNames {
		if err := linkOrCopy(filepath.Join(live, name), filepath.Join(store, name)); err != nil {
			if errors.Is(err, fs.ErrNotExist) { // compacted away meanwhile
				return nil, errStaleSnapshot
			}
			return nil, err
		}
		// Keep git from compacting the base tables in the snapshot.
		if err := os.WriteFile(filepath.Join(store, name+".lock"), nil, 0o644); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(store, "tables.list"), base, 0o644); err != nil {
		return nil, err
	}
	alternates := filepath.Join(private, "objects", "info", "alternates")
	if err := os.WriteFile(alternates, []byte(filepath.Join(common, "objects")+"\n"), 0o644); err != nil {
		return nil, err
	}

	before, err := pg.stashRows(ctx, private)
	if err != nil {
		return nil, err
	}
	at := -1
	for i, r := range before {
		if r.sha == sha {
			at = i
			break
		}
	}
	if at < 0 {
		return nil, ErrStashGone
	}
	if len(before) == 1 {
		_, err = pg.run(ctx, private, "update-ref", "-d", "refs/stash", sha)
	} else {
		_, err = pg.run(ctx, private, "reflog", "delete", "--rewrite", "--updateref", fmt.Sprintf("refs/stash@{%d}", at))
	}
	if err != nil {
		return nil, err
	}
	after, err := pg.stashRows(ctx, private)
	if err != nil {
		return nil, err
	}
	want := append(append([]stashRow{}, before[:at]...), before[at+1:]...)
	if !equalRows(after, want) {
		return nil, fmt.Errorf("gitx: dropping stash %s in a snapshot changed other entries; nothing was changed", sha)
	}
	if after, before := len(after), len(before); after != before-1 {
		return nil, fmt.Errorf("gitx: dropping stash %s in a snapshot left %d of %d entries", sha, after, before)
	}
	next, err := os.ReadFile(filepath.Join(store, "tables.list"))
	if err != nil {
		return nil, err
	}
	nextNames, err := manifestNames(next)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(next, base) || len(nextNames) <= len(baseNames) {
		return nil, fmt.Errorf("gitx: the snapshot's tables were rewritten, not appended to; nothing was changed")
	}
	c.next = next
	c.added = nextNames[len(baseNames):]
	return c, nil
}

// privateGit runs git on the snapshot repository only, never compacting.
func (g Git) privateGit(private string) Git {
	return g.withEnv("GIT_DIR="+private, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_COMMITTER_NAME=agent-desk", "GIT_COMMITTER_EMAIL=agent-desk@local")
}

// publish puts the drop in place if the repository's manifest is still the
// one snapshotted, reporting false, with nothing written, if it is not.
func (c *reftableDrop) publish(ctx context.Context) (bool, error) {
	manifest := filepath.Join(c.live, "tables.list")
	lock, err := lockFile(ctx, manifest+".lock")
	if err != nil {
		return false, err
	}
	published := false
	var created []string
	defer func() {
		if !published {
			_ = lock.Close()
			_ = os.Remove(lock.Name())
			for _, p := range created {
				_ = os.Remove(p)
			}
		}
	}()
	cur, err := os.ReadFile(manifest)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(cur, c.base) {
		return false, nil
	}
	for _, name := range c.added {
		dst := filepath.Join(c.live, name)
		if err := linkOrCopy(filepath.Join(c.private, "reftable", name), dst); err != nil {
			return false, err
		}
		created = append(created, dst)
		if err := syncFile(dst); err != nil {
			return false, err
		}
	}
	if err := syncFile(c.live); err != nil {
		return false, err
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(manifest); err == nil {
		mode = info.Mode().Perm()
	}
	if _, err := lock.Write(c.next); err != nil {
		return false, err
	}
	if err := lock.Chmod(mode); err != nil {
		return false, err
	}
	if err := lock.Sync(); err != nil {
		return false, err
	}
	if err := lock.Close(); err != nil {
		return false, err
	}
	if err := rename(lock.Name(), manifest); err != nil {
		return false, err
	}
	published = true
	_ = syncFile(c.live)
	return true, nil
}

// stashRow is one stash reflog entry as git lists it.
type stashRow struct{ sha, line string }

func equalRows(a, b []stashRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// stashRows lists the stash reflog of the repository at dir (run with
// GIT_DIR set), newest first; none when there is no refs/stash.
func (g Git) stashRows(ctx context.Context, dir string) ([]stashRow, error) {
	if _, err := g.run(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/stash"); err != nil {
		if quietNo(err) {
			return nil, nil
		}
		return nil, err
	}
	raw, err := g.run(ctx, dir, "reflog", "show", "--date=raw", "--format=%H%x1f%gs%x1f%gd", "refs/stash", "--")
	if err != nil {
		return nil, err
	}
	var out []stashRow
	for _, l := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if l == "" {
			continue
		}
		sha, _, _ := strings.Cut(l, "\x1f")
		if !shaRE.MatchString(sha) {
			return nil, fmt.Errorf("gitx: unexpected stash reflog line %q", l)
		}
		out = append(out, stashRow{sha: sha, line: l})
	}
	return out, nil
}

// manifestNames reads a reftable tables.list: one table file name a line.
func manifestNames(manifest []byte) ([]string, error) {
	var out []string
	for _, n := range strings.Split(strings.TrimSuffix(string(manifest), "\n"), "\n") {
		if n == "" && len(manifest) == 0 {
			break
		}
		if n == "" || filepath.Base(n) != n || strings.HasPrefix(n, ".") ||
			!(strings.HasSuffix(n, ".ref") || strings.HasSuffix(n, ".log")) {
			return nil, fmt.Errorf("gitx: unexpected reftable table name %q", n)
		}
		out = append(out, n)
	}
	return out, nil
}

// emptyDir removes what is in dir.
func emptyDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// linkOrCopy makes dst the file src, by a hard link or else a copy; it
// never replaces an existing dst.
func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil || errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist) {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}

// syncFile flushes path (a file or directory) to disk.
func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
