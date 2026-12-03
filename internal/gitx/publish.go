package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"agent-desk/internal/proc"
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

// pushRemote is the remote a plain `git push` of branch goes to:
// branch.<b>.pushRemote, else remote.pushDefault, else branch.<b>.remote;
// "" when there is none, for a first publication.
func (g Git) pushRemote(ctx context.Context, root, branch string) string {
	for _, key := range []string{"branch." + branch + ".pushRemote", "remote.pushDefault", "branch." + branch + ".remote"} {
		if out, _ := g.run(ctx, root, "config", "--get", key); strings.TrimSpace(out) != "" {
			return strings.TrimSpace(out)
		}
	}
	return ""
}

// ErrSourceMoved is returned when a branch being pushed got a commit after
// the push read it: nothing is sent, and pushing again sends the new one.
var ErrSourceMoved = errors.New("gitx: the branch moved during the push")

// ErrUnsupportedPush is returned when a branch holding a private snapshot
// would go where git's configuration sends it, but that cannot be followed
// exactly: nothing is pushed.
var ErrUnsupportedPush = errors.New("gitx: this push configuration cannot be followed without the private snapshot; push from a terminal")

// pushPublishable pushes branch, as of tip, a commit the caller has read
// once and checked, to t as publishable gives it: tip itself when its
// history holds no snapshot the remote lacks, or else its replayed commit.
// Nothing is read from the live branch or HEAD again, so a commit made
// meanwhile does not go, and only that one ref goes: no tags follow it.
// setUpstream makes the branch track t afterwards, as a first publication
// does, so a plain `git push` of the local history, which may still hold
// the snapshot, is refused as not a fast-forward. A published commit the
// local history contains as it is would let such a push through, so then
// the branch tracks nothing; and when the remote has it already there is
// nothing to publish.
func (g Git) pushPublishable(ctx context.Context, root, branch, tip string, t pushTarget, setUpstream bool) error {
	if !revRE.MatchString(tip) || tip == "HEAD" || !strings.HasPrefix(t.ref, "refs/heads/") {
		return fmt.Errorf("gitx: bad publication of %q to %q", tip, t.ref)
	}
	commit, rewritten, err := g.publishable(ctx, root, tip, t.remote)
	if err != nil {
		return err
	}
	inside := rewritten && g.isAncestor(ctx, root, commit, tip)
	if inside {
		if out, err := g.run(ctx, root, "rev-list", "-n1", commit, "--not", "--remotes="+t.remote); err == nil && strings.TrimSpace(out) == "" {
			return ErrNothingToPublish
		}
	}
	if _, err := g.run(ctx, root, "push", "--no-follow-tags", t.remote, commit+":"+t.ref); err != nil {
		return err
	}
	switch {
	case inside && t.tracked:
		_, _ = g.run(ctx, root, "branch", "--unset-upstream", branch)
	case !inside && setUpstream:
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

// plannedRef is one ref a push would update: from the local ref src, whose
// object is object, to dst on the remote, forced or not, creating dst when
// isNew is set.
type plannedRef struct {
	src, dst, object string
	force, isNew     bool
}

// planPush is exactly what a plain `git push` to remote would send from
// root, as git's own dry run plans it: every ref push.default, a matching
// push or remote.<r>.push selects, each pinned to the object its source
// names now. Refs already up to date are left out. A deletion, or a source
// that is no branch or tag, is an error: nothing is pushed then.
func (g Git) planPush(ctx context.Context, root, remote string) ([]plannedRef, error) {
	if !validRemoteName(remote) {
		return nil, fmt.Errorf("gitx: unsupported push remote %q", remote)
	}
	out, err := g.dryRunPush(ctx, root, remote)
	if err != nil {
		return nil, err
	}
	var plan []plannedRef
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 2 || len(f[0]) != 1 {
			continue // "To <url>", "Done"
		}
		flag := f[0]
		if flag == "=" {
			continue
		}
		src, dst, ok := strings.Cut(f[1], ":")
		switch {
		case !ok || flag == "-" || src == "":
			return nil, fmt.Errorf("%w: the push would delete %s", ErrUnsupportedPush, dst)
		case !strings.HasPrefix(src, "refs/heads/") && !strings.HasPrefix(src, "refs/tags/"),
			!strings.HasPrefix(dst, "refs/heads/") && !strings.HasPrefix(dst, "refs/tags/"):
			return nil, fmt.Errorf("%w: the push would send %s to %s", ErrUnsupportedPush, src, dst)
		}
		obj, err := g.run(ctx, root, "rev-parse", "--verify", "-q", src)
		if err != nil {
			return nil, err
		}
		plan = append(plan, plannedRef{src: src, dst: dst, object: strings.TrimSpace(obj), force: flag == "+", isNew: flag == "*"})
	}
	return plan, nil
}

// pushPlanned pushes plan, the refs planPush planned for branch's
// checkout, read as head when the push began, to remote, each
// from the object checked, none holding a private snapshot the remote
// lacks. The one exception is a plan of branch alone, which goes as
// pushPublishable sends it, without the snapshot. Any other plan that would
// carry a snapshot is refused before anything is sent.
func (g Git) pushPlanned(ctx context.Context, root, branch, head, remote string, plan []plannedRef) error {
	if len(plan) == 0 {
		return nil
	}
	for _, p := range plan {
		if p.src == "refs/heads/"+branch && p.object != head {
			return fmt.Errorf("%w: %s moved while the push was being planned; push again", ErrSourceMoved, branch)
		}
	}
	// Only the refs planned go, each from the object checked: no tag
	// made since follows them.
	args := []string{"push", "--porcelain", "--no-follow-tags", remote}
	for _, p := range plan {
		commit, err := g.run(ctx, root, "rev-parse", "--verify", "-q", p.object+"^{commit}")
		if err != nil {
			return fmt.Errorf("%w: %s is not a commit", ErrUnsupportedPush, p.src)
		}
		if _, rewritten, err := g.publishable(ctx, root, strings.TrimSpace(commit), remote); err != nil {
			return err
		} else if rewritten {
			if len(plan) != 1 || p.src != "refs/heads/"+branch || !strings.HasPrefix(p.dst, "refs/heads/") {
				return fmt.Errorf("%w: %s holds a private snapshot and the push would send other refs too", ErrUnsupportedPush, p.src)
			}
			get := func(key string) string {
				out, _ := g.run(ctx, root, "config", "--get", key)
				return strings.TrimSpace(out)
			}
			tracked := get("branch."+branch+".remote") == remote && get("branch."+branch+".merge") == p.dst
			return g.pushPublishable(ctx, root, branch, strings.TrimSpace(commit), pushTarget{remote: remote, ref: p.dst, tracked: tracked}, false)
		}
		spec := p.object + ":" + p.dst
		if p.force {
			spec = "+" + spec
		}
		args = append(args, spec)
	}
	_, err := g.run(ctx, root, args...)
	return err
}

// dryRunPush is git's porcelain plan for a plain push to remote. A plan
// with refs git would refuse, as a local history holding a snapshot the
// remote's branch lacks, exits 1 and is still a plan; any other failure is
// an error.
func (g Git) dryRunPush(ctx context.Context, root, remote string) (string, error) {
	env := g.Env
	if env == nil {
		env = proc.CleanEnv(os.Environ())
	}
	env = append(slices.Clone(env), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	args := append(slices.Clone(safeArgs), "push", "--dry-run", "--porcelain", remote)
	out, truncated, err := proc.OutputLimited(ctx, proc.Spec{Path: g.Path, Args: args, Dir: root, Env: env}, maxOutput)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && strings.Contains(string(out), "\nDone") {
		err = nil
	}
	if err != nil {
		return "", gitError("push", err)
	}
	if truncated {
		return "", fmt.Errorf("gitx: git push wrote more than %d bytes", maxOutput)
	}
	return string(out), nil
}
