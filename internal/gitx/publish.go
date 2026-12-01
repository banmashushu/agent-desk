package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

// ErrSnapshotDependency is returned when a branch's own commits cannot be
// published without the parent's private uncommitted changes that a child
// worktree was started on: they change files only that snapshot has, or a
// merge brought the snapshot in.
var ErrSnapshotDependency = errors.New("gitx: the branch's commits build on the parent's uncommitted changes, which are not published")

// publishable is the commit to push for HEAD in root: HEAD itself when no
// commit on its way to the remotes is an agent-desk snapshot of a parent's
// uncommitted changes, or else the same history with each snapshot left out
// and the commits after it replayed onto the commit before it. A replayed
// commit keeps its author, committer, dates and message, so replaying the
// same history again gives the same commits and a later push fast-forwards.
// rewritten reports whether the commit is not HEAD.
func (g Git) publishable(ctx context.Context, root string) (commit string, rewritten bool, err error) {
	head, err := g.Head(ctx, root)
	if err != nil {
		return "", false, err
	}
	// Commits the remotes have already are published as they are.
	out, err := g.run(ctx, root, "rev-list", "--topo-order", "--reverse", "--parents", head, "--not", "--remotes")
	if err != nil {
		return "", false, err
	}
	var commits [][]string
	snapshots := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			commits = append(commits, f)
		}
	}
	if len(commits) == 0 {
		return head, false, nil
	}
	marks, err := g.run(ctx, root, "log", "--format=%H%x1f%ce%x1f%s", head, "--not", "--remotes")
	if err != nil {
		return "", false, err
	}
	for _, line := range strings.Split(marks, "\n") {
		f := strings.Split(line, "\x1f")
		if len(f) == 3 && f[1] == snapshotEmail && f[2] == snapshotSubject {
			snapshots[f[0]] = true
		}
	}
	if len(snapshots) == 0 {
		return head, false, nil
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return "", false, err
	}
	mapped := map[string]string{}
	to := func(c string) string {
		if m, ok := mapped[c]; ok {
			return m
		}
		return c
	}
	for _, f := range commits {
		c, parents := f[0], f[1:]
		if snapshots[c] {
			if len(parents) != 1 {
				return "", false, ErrSnapshotDependency
			}
			mapped[c] = to(parents[0])
			continue
		}
		same := true
		for _, p := range parents {
			same = same && to(p) == p
		}
		if same {
			continue
		}
		if len(parents) != 1 {
			return "", false, ErrSnapshotDependency
		}
		next, err := s.replay(ctx, root, c, parents[0], to(parents[0]))
		if err != nil {
			return "", false, err
		}
		mapped[c] = next
	}
	return to(head), to(head) != head, nil
}

// replay makes the commit that changes onto what commit changed from its
// parent, with commit's message, author and committer.
func (g Git) replay(ctx context.Context, root, commit, parent, onto string) (string, error) {
	patch, err := g.diff(ctx, root, append(append([]string{"diff", "--full-index"}, patchArgs...), parent, commit, "--")...)
	if err != nil {
		return "", err
	}
	tmpIdx, cleanup, err := tempIndexPath()
	if err != nil {
		return "", err
	}
	defer cleanup()
	idx := g.withEnv("GIT_INDEX_FILE=" + tmpIdx)
	if _, err := idx.run(ctx, root, "read-tree", onto); err != nil {
		return "", err
	}
	if patch != "" {
		f, err := os.CreateTemp("", "agent-desk-publish-*.patch")
		if err != nil {
			return "", fmt.Errorf("gitx: publish: %w", err)
		}
		defer os.Remove(f.Name())
		_, werr := f.WriteString(patch)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return "", fmt.Errorf("gitx: publish: %w", werr)
		}
		if _, err := idx.run(ctx, root, "apply", "--cached", "--binary", "--whitespace=nowarn", f.Name()); err != nil {
			return "", fmt.Errorf("%w: %v", ErrSnapshotDependency, err)
		}
	}
	tree, err := idx.run(ctx, root, "write-tree")
	if err != nil {
		return "", err
	}
	who, err := g.run(ctx, root, "log", "-1", "--date=raw", "--format=%an%x00%ae%x00%ad%x00%cn%x00%ce%x00%cd", commit)
	if err != nil {
		return "", err
	}
	w := strings.Split(strings.TrimRight(who, "\n"), "\x00")
	if len(w) != 6 {
		return "", fmt.Errorf("gitx: publish: unreadable commit %s", commit)
	}
	raw, err := g.run(ctx, root, "cat-file", "commit", commit)
	if err != nil {
		return "", err
	}
	_, msg, _ := strings.Cut(raw, "\n\n")
	mf, err := os.CreateTemp("", "agent-desk-publish-msg-*")
	if err != nil {
		return "", fmt.Errorf("gitx: publish: %w", err)
	}
	defer os.Remove(mf.Name())
	_, werr := mf.WriteString(msg)
	if cerr := mf.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return "", fmt.Errorf("gitx: publish: %w", werr)
	}
	ident := g.withEnv(
		"GIT_AUTHOR_NAME="+w[0], "GIT_AUTHOR_EMAIL="+w[1], "GIT_AUTHOR_DATE="+w[2],
		"GIT_COMMITTER_NAME="+w[3], "GIT_COMMITTER_EMAIL="+w[4], "GIT_COMMITTER_DATE="+w[5],
	)
	out, err := ident.run(ctx, root, "commit-tree", "--no-gpg-sign", strings.TrimSpace(tree), "-p", onto, "-F", mf.Name())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// pushPublishable pushes HEAD's branch to remote's ref as publishable
// gives it. A history without snapshots goes as git would push it, with
// args; one with snapshots goes as its replayed commit, and the branch then
// tracks the pushed ref, so a plain `git push` of the local history, which
// still holds the snapshot, is refused as not a fast-forward.
func (g Git) pushPublishable(ctx context.Context, root, remote, ref, branch string, plain ...string) error {
	commit, rewritten, err := g.publishable(ctx, root)
	if err != nil {
		return err
	}
	if !rewritten {
		_, err = g.run(ctx, root, plain...)
		return err
	}
	if _, err := g.run(ctx, root, "push", remote, commit+":"+ref); err != nil {
		return err
	}
	if branch != "" && strings.HasPrefix(ref, "refs/heads/") {
		_, _ = g.run(ctx, root, "branch", "--set-upstream-to="+remote+"/"+strings.TrimPrefix(ref, "refs/heads/"), "--", branch)
	}
	return nil
}
