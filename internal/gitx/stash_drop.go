package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// stashLockWait bounds how long dropStash waits for another git process
// holding refs/stash.lock.
const stashLockWait = 3 * time.Second

// stashDropHook, when set (by tests), is called with "locking" just before
// refs/stash is locked, "locked" once it is, "deleting" before the only
// stash's refs/stash is deleted, and, in a reftable repository,
// "reftable-publish" between the private drop and its publishing.
var stashDropHook func(stage string)

// rename is os.Rename; tests make it fail.
var rename = os.Rename

func hookStashDrop(stage string) {
	if stashDropHook != nil {
		stashDropHook(stage)
	}
}

// dropStash removes the stash whose commit is sha from the stash list,
// leaving every other entry, its message and its place as they were.
//
// git can only drop a stash by position (stash@{N}), and a stash pushed by
// another git client between finding sha's position and dropping it would
// shift the positions. So, as git itself does, refs/stash is locked
// (refs/stash.lock, which every git client takes to push a stash), and
// under the lock the entry is found by its SHA and removed from the
// reflog. A client pushing meanwhile waits for the lock, as it would for
// `git stash drop`. A repository using the reftable ref format, whose
// reflog is not a text file, goes through dropStashReftable.
func (g Git) dropStash(ctx context.Context, root, sha string) error {
	common, reftable, err := g.refStore(ctx, root)
	if err != nil {
		return err
	}
	if reftable {
		return g.dropStashReftable(ctx, root, common, sha)
	}
	for range 5 {
		last, err := dropStashLocked(ctx, common, sha)
		if err != nil || !last {
			return err
		}
		// sha is the only stash: delete refs/stash (packed or not) and its
		// reflog, if it still names sha; a push since makes git refuse, and
		// the next round drops sha from among the entries then.
		hookStashDrop("deleting")
		if _, err := g.run(ctx, root, "update-ref", "-d", "refs/stash", sha); err == nil {
			return nil
		}
	}
	return ErrStashMoved
}

// refStore returns the repository's common git directory and whether its
// refs are kept in reftable.
func (g Git) refStore(ctx context.Context, root string) (common string, reftable bool, err error) {
	out, err := g.run(ctx, root, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", false, err
	}
	common = strings.TrimSpace(out)
	if !filepath.IsAbs(common) {
		common = filepath.Join(root, common)
	}
	_, err = os.Stat(filepath.Join(common, "reftable"))
	return common, err == nil, nil
}

func (g Git) commonDir(ctx context.Context, root string) (string, error) {
	common, _, err := g.refStore(ctx, root)
	return common, err
}

// reflogLine is one line of a reflog: "<old> <new> <who> <when>\t<msg>".
type reflogLine struct{ old, new, rest string }

func parseReflog(data string) ([]reflogLine, error) {
	var out []reflogLine
	for _, l := range strings.Split(strings.TrimSuffix(data, "\n"), "\n") {
		if l == "" {
			continue
		}
		old, after, ok1 := strings.Cut(l, " ")
		nw, rest, ok2 := strings.Cut(after, " ")
		if !ok1 || !ok2 || !shaRE.MatchString(nw) {
			return nil, fmt.Errorf("gitx: unexpected stash reflog line %q", l)
		}
		out = append(out, reflogLine{old: old, new: nw, rest: rest})
	}
	return out, nil
}

func (l reflogLine) String() string { return l.old + " " + l.new + " " + l.rest + "\n" }

// dropStashLocked removes sha's entry from the stash reflog under
// refs/stash.lock. It returns last, having changed nothing, when sha is the
// only entry, for the caller to delete refs/stash.
//
// Everything is written aside first: the new reflog to logs/refs/stash.lock
// and, when the newest entry goes, refs/stash's new value to the held
// refs/stash.lock. Then, still under the lock, the reflog is put in place,
// and last the ref (which lets go of the lock). Should putting the ref in
// place fail, the old reflog is put back before the lock is let go, so an
// error leaves the stash list as it was, its ref and reflog agreeing.
func dropStashLocked(ctx context.Context, common, sha string) (last bool, err error) {
	hookStashDrop("locking")
	refPath := filepath.Join(common, "refs", "stash")
	lock, err := lockFile(ctx, refPath+".lock")
	if err != nil {
		return false, err
	}
	released := false
	defer func() {
		if !released {
			_ = lock.Close()
			_ = os.Remove(lock.Name())
		}
	}()
	hookStashDrop("locked")

	logPath := filepath.Join(common, "logs", "refs", "stash")
	data, err := os.ReadFile(logPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, ErrStashGone
	}
	if err != nil {
		return false, err
	}
	lines, err := parseReflog(string(data))
	if err != nil {
		return false, err
	}
	// The newest entry is the last line; stash@{0} is the newest.
	at := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i].new == sha {
			at = i
			break
		}
	}
	if at < 0 {
		return false, ErrStashGone
	}
	if len(lines) == 1 {
		return true, nil
	}
	kept := withoutReflogLine(lines, at, sha)
	newTip := at == len(lines)-1

	// Write everything aside.
	var b strings.Builder
	for _, l := range kept {
		b.WriteString(l.String())
	}
	logTmp, err := writeAside(ctx, logPath, b.String())
	if err != nil {
		return false, err
	}
	if newTip {
		if _, err := lock.WriteString(kept[len(kept)-1].new + "\n"); err != nil {
			_ = os.Remove(logTmp)
			return false, err
		}
		if err := lock.Sync(); err != nil {
			_ = os.Remove(logTmp)
			return false, err
		}
	}
	if err := lock.Close(); err != nil {
		_ = os.Remove(logTmp)
		return false, err
	}

	// Put it in place: the reflog, then the ref.
	if err := rename(logTmp, logPath); err != nil {
		_ = os.Remove(logTmp)
		return false, err
	}
	if !newTip {
		return false, nil // refs/stash still names the newest entry
	}
	if err := rename(lock.Name(), refPath); err != nil {
		if rerr := putBack(ctx, logPath, string(data)); rerr != nil {
			return false, fmt.Errorf("gitx: dropping the newest stash failed (%v), and its reflog could not be put back (%v): refs/stash names %s but `git stash list` no longer shows it", err, rerr, sha)
		}
		return false, err
	}
	released = true
	return false, nil
}

// withoutReflogLine drops line at (whose new SHA is sha) as `git reflog
// delete --rewrite` does: the line after it starts from the one before.
func withoutReflogLine(lines []reflogLine, at int, sha string) []reflogLine {
	kept := make([]reflogLine, 0, len(lines)-1)
	kept = append(kept, lines[:at]...)
	kept = append(kept, lines[at+1:]...)
	if at < len(kept) {
		prev := strings.Repeat("0", len(sha))
		if at > 0 {
			prev = kept[at-1].new
		}
		kept[at] = reflogLine{old: prev, new: kept[at].new, rest: kept[at].rest}
	}
	return kept
}

// putBack writes data back to path through path.lock.
func putBack(ctx context.Context, path, data string) error {
	tmp, err := writeAside(ctx, path, data)
	if err != nil {
		return err
	}
	if err := rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// lockFile takes a git lock file, waiting a while for another git process
// to let go of it.
func lockFile(ctx context.Context, path string) (*os.File, error) {
	deadline := time.Now().Add(stashLockWait)
	for {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("gitx: %s is held by another git process; try again", filepath.Base(path))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// writeAside writes data to path.lock, as git writes a reflog before it
// replaces it, keeping path's permissions, and returns path.lock.
func writeAside(ctx context.Context, path, data string) (string, error) {
	mode := fs.FileMode(0o666)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	f, err := lockFile(ctx, path+".lock")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	err = func() error {
		if _, err := f.WriteString(data); err != nil {
			return err
		}
		if err := f.Chmod(mode); err != nil {
			return err
		}
		return f.Sync()
	}()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}
