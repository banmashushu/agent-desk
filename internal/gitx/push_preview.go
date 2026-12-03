package gitx

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrPushChanged is returned when confirming a push preview finds that the
// push would now go from another repository, branch or commit, to another
// remote or ref, or change the remote differently than the preview showed:
// nothing is sent, and the push must be previewed again.
var ErrPushChanged = errors.New("gitx: what the push would send changed since it was previewed; review the push again")

// PushCommit summarizes one local commit that Push will send to the remote.
type PushCommit struct {
	Hash    string
	Subject string
	Author  string
	RelDate string
}

// PushRef is one ref a push sends: the local ref Src, as the object it
// named when the push was planned, to Dst on the remote, forced or not,
// creating Dst when New is set.
type PushRef struct {
	Src, Dst, Object string
	Force, New       bool
}

// PushPlan is what a push of the checked-out branch sends, as Push itself
// plans it: from the repository Root, with Branch at the commit Head, to
// Remote, exactly the refs listed, each pinned to its object. First marks
// a first publication of a branch with no push destination of its own: to
// origin under its own name, tracked afterwards. A preview carries the
// plan it shows, and PushConfirmed sends only that plan.
type PushPlan struct {
	Root   string
	Branch string
	Head   string
	Remote string
	First  bool
	Refs   []PushRef
}

func (p PushPlan) same(q PushPlan) bool {
	return p.Root == q.Root && p.Branch == q.Branch && p.Head == q.Head &&
		p.Remote == q.Remote && p.First == q.First && slices.Equal(p.Refs, q.Refs)
}

// PushPreview lists the destination, outgoing commits, and aggregated changed
// files that pushing the checked-out branch would send, with the plan that
// confirming it sends.
type PushPreview struct {
	Branch    string
	Target    string
	NewBranch bool
	Commits   []PushCommit
	Files     []FileChange
	Plan      PushPlan
}

// planBranchPush is what Push sends from root now: the checked-out branch
// and its commit, read once, and the refs git's own push would update, or
// the first publication to origin.
func (g Git) planBranchPush(ctx context.Context, root string) (PushPlan, error) {
	out, err := g.run(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	branch := strings.TrimSpace(out)
	if err != nil || !validBranchName(branch) {
		return PushPlan{}, ErrBadBranchName
	}
	head, err := g.Head(ctx, root)
	if err != nil {
		return PushPlan{}, err
	}
	plan := PushPlan{Root: root, Branch: branch, Head: head}
	ref := "refs/heads/" + branch
	remote := g.pushRemote(ctx, root, branch)
	if remote == "" {
		// A first publication: to origin, under its own name, tracked.
		_, missing := g.run(ctx, root, "rev-parse", "--verify", "-q", "refs/remotes/origin/"+branch)
		plan.Remote, plan.First = "origin", true
		plan.Refs = []PushRef{{Src: ref, Dst: ref, Object: head, New: missing != nil}}
		return plan, nil
	}
	plan.Remote = remote
	planned, err := g.planPush(ctx, root, remote)
	if err != nil {
		return PushPlan{}, err
	}
	for _, p := range planned {
		if p.src == ref && p.object != head {
			return PushPlan{}, fmt.Errorf("%w: %s moved while the push was being planned; push again", ErrSourceMoved, branch)
		}
		plan.Refs = append(plan.Refs, PushRef{Src: p.src, Dst: p.dst, Object: p.object, Force: p.force, New: p.isNew})
	}
	return plan, nil
}

// sendPush sends plan: a first publication as pushPublishable does, any
// other plan as pushPlanned does, each from the objects pinned.
func (g Git) sendPush(ctx context.Context, plan PushPlan) error {
	if plan.First {
		if len(plan.Refs) != 1 {
			return fmt.Errorf("gitx: bad first publication of %q", plan.Branch)
		}
		t := pushTarget{remote: plan.Remote, ref: plan.Refs[0].Dst}
		return g.pushPublishable(ctx, plan.Root, plan.Branch, plan.Head, t, true)
	}
	refs := make([]plannedRef, 0, len(plan.Refs))
	for _, r := range plan.Refs {
		refs = append(refs, plannedRef{src: r.Src, dst: r.Dst, object: r.Object, force: r.Force, isNew: r.New})
	}
	return g.pushPlanned(ctx, plan.Root, plan.Branch, plan.Head, plan.Remote, refs)
}

// PushConfirmed sends want, the plan of a push preview the user confirmed,
// from dir's repository, only while a push from there would still send
// exactly that: the same repository, branch and commit, the same remote,
// and the same refs, objects and kinds of update. Otherwise nothing is
// sent and ErrPushChanged asks for a new preview.
func (g Git) PushConfirmed(ctx context.Context, dir string, want PushPlan) error {
	if want.Root == "" || want.Head == "" {
		return fmt.Errorf("%w: no preview was confirmed", ErrPushChanged)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	if root != want.Root {
		return fmt.Errorf("%w: the preview was of %s, not %s", ErrPushChanged, want.Root, root)
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	now, err := s.planBranchPush(ctx, root)
	if err != nil {
		return err
	}
	if !now.same(want) {
		return ErrPushChanged
	}
	return s.sendPush(ctx, now)
}

// PushPreview computes what Push(ctx, dir) would send for the currently
// checked-out branch, from the same plan Push follows: its destination,
// the commits the destination remote lacks (without any private snapshot,
// which never goes), and the files they change.
func (g Git) PushPreview(ctx context.Context, dir string) (PushPreview, error) {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return PushPreview{}, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return PushPreview{}, err
	}
	plan, err := s.planBranchPush(ctx, root)
	if err != nil {
		return PushPreview{}, err
	}
	preview := PushPreview{Branch: plan.Branch, Target: plan.Remote + "/" + plan.Branch, Plan: plan}
	var branchRef *PushRef
	for i := range plan.Refs {
		if plan.Refs[i].Src == "refs/heads/"+plan.Branch {
			branchRef = &plan.Refs[i]
			break
		}
	}
	if branchRef == nil {
		// The branch itself is up to date; any other planned ref is listed
		// by the plan.
		return preview, nil
	}
	dst := strings.TrimPrefix(branchRef.Dst, "refs/heads/")
	preview.Target = plan.Remote + "/" + dst
	preview.NewBranch = branchRef.New
	preview.Commits = s.outgoingCommits(ctx, root, plan.Head, plan.Remote)
	if len(preview.Commits) > 0 {
		base := s.previewBase(ctx, root, plan.Head, plan.Remote, dst, branchRef.New)
		preview.Files = s.outgoingFiles(ctx, root, base, plan.Head)
	}
	return preview, nil
}

// outgoingCommits lists, newest first, up to 50 commits of head that no ref
// of remote has, leaving out private snapshots, which are never published.
func (g Git) outgoingCommits(ctx context.Context, root, head, remote string) []PushCommit {
	raw, err := g.run(ctx, root, "log", "-n", "50", "--format=%h\x1f%s\x1f%an\x1f%cr\x1f%ce", head, "--not", "--remotes="+remote)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []PushCommit
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		parts := strings.SplitN(line, "\x1f", 5)
		if len(parts) < 5 {
			continue
		}
		if parts[4] == snapshotEmail && parts[1] == snapshotSubject {
			continue
		}
		out = append(out, PushCommit{Hash: parts[0], Subject: parts[1], Author: parts[2], RelDate: parts[3]})
	}
	return out
}

// previewBase is the commit the outgoing files are compared with: where
// head left the destination branch's remote-tracking ref, else where it
// left remote's default branch, else "" for a history remote has none of.
func (g Git) previewBase(ctx context.Context, root, head, remote, dst string, isNew bool) string {
	var cands []string
	if !isNew {
		cands = append(cands, "refs/remotes/"+remote+"/"+dst)
	}
	cands = append(cands, remote+"/HEAD", remote+"/main", remote+"/master")
	for _, cand := range cands {
		if mb, err := g.run(ctx, root, "merge-base", cand, head); err == nil && strings.TrimSpace(mb) != "" {
			return strings.TrimSpace(mb)
		}
	}
	return ""
}

// outgoingFiles aggregates the files changed from base (the empty tree
// when "") to head.
func (g Git) outgoingFiles(ctx context.Context, root, base, head string) []FileChange {
	const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	if base == "" {
		base = emptyTree
	}
	diffCall := func(kind string) string {
		args := append([]string{"diff", kind, "-z"}, diffArgs...)
		out, _ := g.run(ctx, root, append(args, base, head, "--")...)
		return out
	}
	statusOut := diffCall("--name-status")
	if statusOut == "" {
		return nil
	}
	return parseFileChanges(statusOut, diffCall("--numstat"))
}

// PushPreview delegates to w.Git.PushPreview.
func (w *Worktrees) PushPreview(ctx context.Context, dir string) (PushPreview, error) {
	return w.Git.PushPreview(ctx, dir)
}

// PushConfirmed delegates to w.Git.PushConfirmed.
func (w *Worktrees) PushConfirmed(ctx context.Context, dir string, plan PushPlan) error {
	return w.Git.PushConfirmed(ctx, dir, plan)
}
