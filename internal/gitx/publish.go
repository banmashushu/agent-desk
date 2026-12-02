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

// ErrNothingToPublish is returned when a branch has no commits of its own
// on top of the private snapshot it was started on: there is nothing to push.
var ErrNothingToPublish = errors.New("gitx: the branch has no commits of its own to publish yet")

// ErrDiverged is returned when the branch and its upstream both have commits
// the other lacks.
var ErrDiverged = errors.New("gitx: the branch and its upstream have diverged")

// publishable is the commit to push for tip in root, to remote: tip itself
// when no commit remote lacks is an agent-desk snapshot of a parent's
// uncommitted changes, or else the same history with each snapshot left out
// and the commits after it replayed onto the commit before it. Only remote's
// own refs bound the history looked at: what another remote has says nothing
// about what this one lacks. A replayed commit keeps its author, committer,
// dates and message, so replaying the same history again gives the same
// commits and a later push fast-forwards. rewritten reports whether the
// commit is not tip.
func (g Git) publishable(ctx context.Context, root, tip, remote string) (commit string, rewritten bool, err error) {
	if !revRE.MatchString(tip) || !validRemoteName(remote) {
		return "", false, fmt.Errorf("gitx: bad publication %q to %q", tip, remote)
	}
	not := []string{"--not", "--remotes=" + remote}
	out, err := g.run(ctx, root, append([]string{"rev-list", "--topo-order", "--reverse", "--parents", tip}, not...)...)
	if err != nil {
		return "", false, err
	}
	var commits [][]string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			commits = append(commits, f)
		}
	}
	if len(commits) == 0 {
		return tip, false, nil
	}
	marks, err := g.run(ctx, root, append([]string{"log", "--format=%H%x1f%ce%x1f%s", tip}, not...)...)
	if err != nil {
		return "", false, err
	}
	snapshots := map[string]bool{}
	for _, line := range strings.Split(marks, "\n") {
		f := strings.Split(line, "\x1f")
		if len(f) == 3 && f[1] == snapshotEmail && f[2] == snapshotSubject {
			snapshots[f[0]] = true
		}
	}
	if len(snapshots) == 0 {
		return tip, false, nil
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
	return to(tip), to(tip) != tip, nil
}

func validRemoteName(name string) bool {
	return name != "" && !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, " \t\n:*?[\\^~") && !strings.Contains(name, "..")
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

// pushTarget is where a push of branch goes: the remote and the ref there.
type pushTarget struct {
	remote, ref string
	// tracked is set when the push goes to the branch's own upstream.
	tracked bool
}

// pushDestination is where git itself would push branch with a plain
// `git push`: branch.<b>.pushRemote, else remote.pushDefault, else
// branch.<b>.remote, else origin; and there the ref a single
// remote.<r>.push mapping of the branch names, or else the one push.default
// names. ok is false when git would not push the branch at all without
// being told where, as a branch with no upstream and no push remote of its
// own. An error says git would push somewhere this cannot follow exactly.
func (g Git) pushDestination(ctx context.Context, root, branch string) (pushTarget, bool, error) {
	get := func(key string) string {
		out, _ := g.run(ctx, root, "config", "--get", key)
		return strings.TrimSpace(out)
	}
	upRemote, upRef := get("branch."+branch+".remote"), get("branch."+branch+".merge")
	remote := get("branch." + branch + ".pushRemote")
	if remote == "" {
		remote = get("remote.pushDefault")
	}
	if remote == "" {
		if upRemote == "" {
			return pushTarget{}, false, nil // nowhere yet: a first publication
		}
		remote = upRemote
	}
	if !validRemoteName(remote) {
		return pushTarget{}, false, fmt.Errorf("gitx: unsupported push remote %q", remote)
	}
	central := remote == upRemote && upRef != ""
	same := "refs/heads/" + branch
	specs, _ := g.run(ctx, root, "config", "--get-all", "remote."+remote+".push")
	if specs = strings.TrimSpace(specs); specs != "" {
		ref, err := mappedRef(specs, branch)
		if err != nil {
			return pushTarget{remote: remote}, false, err
		}
		return pushTarget{remote: remote, ref: ref, tracked: central && upRef == ref}, true, nil
	}
	switch mode := get("push.default"); mode {
	case "nothing":
		return pushTarget{}, false, fmt.Errorf("gitx: push.default=nothing")
	case "current", "matching":
		return pushTarget{remote: remote, ref: same, tracked: central && upRef == same}, true, nil
	case "upstream", "tracking":
		if !central {
			return pushTarget{}, false, nil
		}
		return pushTarget{remote: remote, ref: upRef, tracked: true}, true, nil
	default: // simple
		if remote != upRemote {
			return pushTarget{remote: remote, ref: same}, true, nil
		}
		if !central || upRef != same {
			return pushTarget{}, false, nil
		}
		return pushTarget{remote: remote, ref: same, tracked: true}, true, nil
	}
}

// mappedRef is the remote ref the configured push refspecs send branch to:
// only a single, plain refs/heads/<branch>:refs/heads/<name> mapping of it
// is followed. Anything else, forced, wildcard, several mappings or none
// for branch, is an error rather than a guess.
func mappedRef(specs, branch string) (string, error) {
	lines := strings.Split(specs, "\n")
	if len(lines) == 1 {
		src, dst, ok := strings.Cut(strings.TrimSpace(lines[0]), ":")
		if ok && src == "refs/heads/"+branch && strings.HasPrefix(dst, "refs/heads/") &&
			validBranchName(strings.TrimPrefix(dst, "refs/heads/")) && !strings.Contains(dst, "*") {
			return dst, nil
		}
	}
	return "", fmt.Errorf("%w: the remote's push refspecs (%s) do not map %s to a single branch", ErrUnsupportedPush, strings.Join(lines, ", "), branch)
}

// ErrUnsupportedPush is returned when a branch holding a private snapshot
// would go where git's configuration sends it, but that cannot be followed
// exactly: nothing is pushed.
var ErrUnsupportedPush = errors.New("gitx: this push configuration cannot be followed without the private snapshot; push from a terminal")

// pushPublishable pushes HEAD's branch to t as publishable gives it. A
// history without snapshots goes as git would push it, with plain; one with
// snapshots goes as its replayed commit. setUpstream makes the branch track
// t afterwards, as a first publication does, so a plain `git push` of the
// local history, which still holds the snapshot, is refused as not a
// fast-forward. A published commit the local history contains as it is
// would let such a push through, so then the branch tracks nothing; and
// when the remote has it already there is nothing to publish.
func (g Git) pushPublishable(ctx context.Context, root, branch string, t pushTarget, setUpstream bool, plain ...string) error {
	head, err := g.Head(ctx, root)
	if err != nil {
		return err
	}
	commit, rewritten, err := g.publishable(ctx, root, head, t.remote)
	if err != nil {
		return err
	}
	if !rewritten {
		_, err = g.run(ctx, root, plain...)
		return err
	}
	inside := g.isAncestor(ctx, root, commit, head)
	if inside {
		if out, err := g.run(ctx, root, "rev-list", "-n1", commit, "--not", "--remotes="+t.remote); err == nil && strings.TrimSpace(out) == "" {
			return ErrNothingToPublish
		}
	}
	if _, err := g.run(ctx, root, "push", t.remote, commit+":"+t.ref); err != nil {
		return err
	}
	switch {
	case inside && t.tracked:
		_, _ = g.run(ctx, root, "branch", "--unset-upstream", branch)
	case !inside && setUpstream && strings.HasPrefix(t.ref, "refs/heads/"):
		_, _ = g.run(ctx, root, "branch", "--set-upstream-to="+t.remote+"/"+strings.TrimPrefix(t.ref, "refs/heads/"), "--", branch)
	}
	return nil
}

func (g Git) isAncestor(ctx context.Context, root, a, b string) bool {
	_, err := g.run(ctx, root, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// pullPublished brings the upstream's new commits into a branch whose
// local history holds a private snapshot the upstream never got: the
// upstream is then compared with the local history as it is published, not
// as it is. ok is false when the branch holds no snapshot the upstream
// lacks, for a plain pull to do.
func (g Git) pullPublished(ctx context.Context, root, branch string) (ok bool, err error) {
	get := func(key string) string {
		out, _ := g.run(ctx, root, "config", "--get", key)
		return strings.TrimSpace(out)
	}
	remote := get("branch." + branch + ".remote")
	if !validRemoteName(remote) || get("branch."+branch+".merge") == "" {
		return false, nil
	}
	head, err := g.Head(ctx, root)
	if err != nil {
		return false, err
	}
	published, rewritten, err := g.publishable(ctx, root, head, remote)
	if err != nil || !rewritten {
		return false, err
	}
	if _, err := g.run(ctx, root, "fetch", remote); err != nil {
		return true, err
	}
	up, err := g.run(ctx, root, "rev-parse", "--verify", "@{u}^{commit}")
	if err != nil {
		return true, err
	}
	up = strings.TrimSpace(up)
	if published, _, err = g.publishable(ctx, root, head, remote); err != nil {
		return true, err
	}
	switch {
	case up == published || g.isAncestor(ctx, root, up, published):
		return true, nil // nothing new upstream
	case !g.isAncestor(ctx, root, published, up):
		return true, ErrDiverged
	}
	// Replay the upstream's new commits onto the local history, then move
	// the checkout there as a fast-forward, which keeps uncommitted work
	// and refuses to overwrite it.
	out, err := g.run(ctx, root, "rev-list", "--reverse", "--parents", up, "^"+published)
	if err != nil {
		return true, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return true, err
	}
	onto := head
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			return true, ErrDiverged
		}
		if onto, err = s.replay(ctx, root, f[0], f[1], onto); err != nil {
			return true, err
		}
	}
	_, err = s.run(ctx, root, "merge", "--ff-only", "-q", onto)
	return true, err
}
