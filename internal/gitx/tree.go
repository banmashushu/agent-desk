package gitx

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrBadBranchName is returned when a branch name is empty or unsafe.
var ErrBadBranchName = errors.New("gitx: invalid branch name")

// ErrDirtyCheckout is returned when switching branches would overwrite
// uncommitted local changes and requires Smart Checkout (stash/pop).
var ErrDirtyCheckout = errors.New("gitx: uncommitted changes would be overwritten by checkout")

// SmartSwitchResult reports what SmartSwitchBranch did with local changes.
type SmartSwitchResult struct {
	Stashed     bool
	PopConflict bool
}

// BranchInfo describes one local branch in a repository, modeled after
// lazygit's Local Branches panel.
type BranchInfo struct {
	Name         string
	Current      bool
	Upstream     string
	Ahead        int
	Behind       int
	Commit       string // short SHA
	Subject      string
	RelDate      string
	WorktreePath string // non-empty when checked out in a linked worktree
}

// RepoWorktree describes one git worktree attached to the repository.
type RepoWorktree struct {
	Path    string
	Branch  string
	Head    string
	Current bool
	Bare    bool
}

// GraphRow is one line of the commit graph (`git log --graph --all`).
// Commit rows have Hash != ""; connector-only lines (e.g. "|\") have Hash == "".
type GraphRow struct {
	Graph   string // ASCII graph prefix ("* ", "|\\", "| * ", ...)
	Hash    string // short commit hash, empty for pure graph connector lines
	Refs    []string
	Subject string
	Author  string
	RelDate string
}

// TagInfo describes one local Git tag in a repository.
type TagInfo struct {
	Name      string
	Hash      string // dereferenced commit short SHA
	Object    string // full ID of the object the tag ref names (the tag object when annotated)
	Subject   string // tag message or commit subject
	RelDate   string
	Annotated bool
}

// GitTree is the snapshot displayed in the lazygit-style Git Tree modal.
type GitTree struct {
	Root      string
	Branch    string // current branch name, or short SHA when detached
	Detached  bool
	Ahead     int
	Behind    int
	Branches  []BranchInfo
	Tags      []TagInfo
	Worktrees []RepoWorktree
	Stashes   []StashEntry
	Graph     []GraphRow
}

// CommitDetail holds the metadata and patch for a single selected commit.
type CommitDetail struct {
	Hash    string
	Author  string
	Date    string
	Subject string
	Body    string
	Stat    string
	// Files are all the files the commit changes, listed apart from Patch
	// so none is lost when Patch is cut short (Truncated).
	Files     []FileChange
	Patch     string
	Truncated bool
}

// CurrentBranch returns the checked-out branch name (or short SHA if detached)
// and ahead/behind counts against its upstream (0, 0 if no upstream).
func (g Git) CurrentBranch(ctx context.Context, dir string) (branch string, ahead, behind int, err error) {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return "", 0, 0, err
	}
	if out, err := g.run(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		branch = strings.TrimSpace(out)
	} else if out, err := g.run(ctx, root, "rev-parse", "--short", "HEAD"); err == nil {
		branch = strings.TrimSpace(out)
	}
	if branch != "" {
		if ab, err := g.run(ctx, root, "rev-list", "--left-right", "--count", "HEAD...@{u}"); err == nil {
			fields := strings.Fields(ab)
			if len(fields) == 2 {
				ahead, _ = strconv.Atoi(fields[0])
				behind, _ = strconv.Atoi(fields[1])
			}
		}
		if ahead > 0 && behind > 0 {
			ahead, behind = g.publishedCounts(ctx, root, branch, ahead, behind)
		}
	}
	return branch, ahead, behind, nil
}

// publishedCounts are ahead and behind for a branch whose local history
// holds a private snapshot its upstream never got: counted from the history
// as it is published, so a branch just published is level with its
// upstream. Otherwise they stay as given.
func (g Git) publishedCounts(ctx context.Context, root, branch string, ahead, behind int) (int, int) {
	out, err := g.run(ctx, root, "config", "--get", "branch."+branch+".remote")
	remote := strings.TrimSpace(out)
	if err != nil || !validRemoteName(remote) {
		return ahead, behind
	}
	head, err := g.Head(ctx, root)
	if err != nil {
		return ahead, behind
	}
	published, rewritten, err := g.publishable(ctx, root, head, remote)
	if err != nil || !rewritten {
		return ahead, behind
	}
	ab, err := g.run(ctx, root, "rev-list", "--left-right", "--count", published+"...@{u}")
	if f := strings.Fields(ab); err == nil && len(f) == 2 {
		a, errA := strconv.Atoi(f[0])
		b, errB := strconv.Atoi(f[1])
		if errA == nil && errB == nil {
			return a, b
		}
	}
	return ahead, behind
}

// LoadTree reads local branches, repo worktrees, and the commit graph for dir's
// repository (up to maxCommits commits, defaulting to 80).
func (g Git) LoadTree(ctx context.Context, dir string, maxCommits int) (GitTree, error) {
	if maxCommits <= 0 {
		maxCommits = 80
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return GitTree{}, err
	}
	out := GitTree{Root: root}

	if sym, err := g.run(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		out.Branch = strings.TrimSpace(sym)
	} else if sha, err := g.run(ctx, root, "rev-parse", "--short", "HEAD"); err == nil {
		out.Branch = strings.TrimSpace(sha)
		out.Detached = true
	}

	out.Worktrees = g.repoWorktrees(ctx, root)
	wtByBranch := map[string]string{}
	for _, wt := range out.Worktrees {
		if wt.Branch != "" && !wt.Current {
			wtByBranch[wt.Branch] = wt.Path
		}
	}

	out.Branches = g.listBranches(ctx, root, wtByBranch)
	for _, b := range out.Branches {
		if b.Current {
			out.Ahead = b.Ahead
			out.Behind = b.Behind
			break
		}
	}
	out.Tags = g.listTags(ctx, root)
	out.Stashes = g.listStashes(ctx, root)
	out.Graph = g.commitGraph(ctx, root, maxCommits)
	return out, nil
}

func (g Git) listBranches(ctx context.Context, root string, wtByBranch map[string]string) []BranchInfo {
	// Tab-delimited fields per branch, sorted with current/recent first.
	const format = "%(HEAD)\x1f%(refname:short)\x1f%(upstream:short)\x1f%(upstream:track,nobracket)\x1f%(objectname:short)\x1f%(committerdate:relative)\x1f%(contents:subject)"
	raw, err := g.run(ctx, root, "for-each-ref", "--sort=-HEAD", "--sort=-committerdate", "--format="+format, "refs/heads")
	if err != nil {
		return nil
	}
	var out []BranchInfo
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x1f")
		if len(parts) < 7 {
			continue
		}
		ahead, behind := parseTrack(parts[3])
		name := parts[1]
		out = append(out, BranchInfo{
			Current:      parts[0] == "*",
			Name:         name,
			Upstream:     parts[2],
			Ahead:        ahead,
			Behind:       behind,
			Commit:       parts[4],
			RelDate:      parts[5],
			Subject:      parts[6],
			WorktreePath: wtByBranch[name],
		})
	}
	return out
}

func parseTrack(track string) (ahead, behind int) {
	for _, part := range strings.Split(track, ",") {
		p := strings.TrimSpace(part)
		if n, ok := strings.CutPrefix(p, "ahead "); ok {
			ahead, _ = strconv.Atoi(strings.TrimSpace(n))
		} else if n, ok := strings.CutPrefix(p, "behind "); ok {
			behind, _ = strconv.Atoi(strings.TrimSpace(n))
		}
	}
	return ahead, behind
}

func (g Git) repoWorktrees(ctx context.Context, root string) []RepoWorktree {
	raw, err := g.run(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil
	}
	absRoot, _ := filepath.EvalSymlinks(root)
	if absRoot == "" {
		absRoot = filepath.Clean(root)
	}
	var out []RepoWorktree
	var cur *RepoWorktree
	flush := func() {
		if cur == nil || cur.Path == "" {
			return
		}
		p, _ := filepath.EvalSymlinks(cur.Path)
		if p == "" {
			p = filepath.Clean(cur.Path)
		}
		cur.Current = p == absRoot
		out = append(out, *cur)
		cur = nil
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &RepoWorktree{Path: strings.TrimPrefix(line, "worktree ")}
		case cur != nil && strings.HasPrefix(line, "HEAD "):
			h := strings.TrimPrefix(line, "HEAD ")
			if len(h) > 7 {
				h = h[:7]
			}
			cur.Head = h
		case cur != nil && strings.HasPrefix(line, "branch "):
			b := strings.TrimPrefix(line, "branch ")
			cur.Branch = strings.TrimPrefix(b, "refs/heads/")
		case cur != nil && line == "bare":
			cur.Bare = true
		}
	}
	flush()
	return out
}

func (g Git) commitGraph(ctx context.Context, root string, maxCommits int) []GraphRow {
	const sep = "\x1f"
	// Use a distinctive marker right after the graph prefix so we can split
	// graph art from commit metadata cleanly.
	const format = "\x1e%h\x1f%D\x1f%s\x1f%an\x1f%cr"
	raw, err := g.run(ctx, root, "log", "--graph", "--all", "--topo-order",
		"-n", strconv.Itoa(maxCommits), "--format="+format)
	if err != nil {
		return nil
	}
	var rows []GraphRow
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		graph, meta, hasCommit := strings.Cut(line, "\x1e")
		if !hasCommit {
			rows = append(rows, GraphRow{Graph: strings.TrimRight(line, " ")})
			continue
		}
		parts := strings.Split(meta, sep)
		if len(parts) < 5 {
			continue
		}
		var refs []string
		if rawRefs := strings.TrimSpace(parts[1]); rawRefs != "" {
			for _, r := range strings.Split(rawRefs, ",") {
				r = strings.TrimSpace(r)
				if r != "" {
					refs = append(refs, r)
				}
			}
		}
		rows = append(rows, GraphRow{
			Graph:   graph,
			Hash:    parts[0],
			Refs:    refs,
			Subject: parts[2],
			Author:  parts[3],
			RelDate: parts[4],
		})
	}
	return rows
}

// CommitDetail returns metadata, diffstat, and unified patch for commit hash.
func (g Git) CommitDetail(ctx context.Context, dir, hash string) (CommitDetail, error) {
	if !revRE.MatchString(hash) {
		return CommitDetail{}, fmt.Errorf("gitx: invalid commit hash %q", hash)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return CommitDetail{}, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return CommitDetail{}, err
	}
	metaRaw, err := s.run(ctx, root, "show", "-s", "--format=%h\x1f%an\x1f%ci\x1f%s\x1f%b", hash)
	if err != nil {
		return CommitDetail{}, err
	}
	parts := strings.SplitN(strings.TrimRight(metaRaw, "\n"), "\x1f", 5)
	if len(parts) < 5 {
		return CommitDetail{}, fmt.Errorf("gitx: unexpected commit header for %s", hash)
	}
	stat, _ := s.run(ctx, root, "show", "--stat", "--format=", hash)
	patchArgs := append([]string{"show", "--format="}, diffArgs...)
	patchArgs = append(patchArgs, hash)
	patch, truncated, err := s.runCapped(ctx, root, maxPatch, patchArgs...)
	if err != nil {
		return CommitDetail{}, err
	}
	files, err := s.commitFiles(ctx, root, hash)
	if err != nil {
		return CommitDetail{}, err
	}
	return CommitDetail{
		Hash:      parts[0],
		Author:    parts[1],
		Date:      parts[2],
		Subject:   parts[3],
		Body:      strings.TrimSpace(parts[4]),
		Stat:      strings.TrimSpace(stat),
		Files:     files,
		Patch:     patch,
		Truncated: truncated,
	}, nil
}

// commitFiles lists the files commit hash changes, as `git show` diffs it,
// with line counts. It is not bounded the way the patch is.
func (g Git) commitFiles(ctx context.Context, root, hash string) ([]FileChange, error) {
	show := func(kind string) (string, error) {
		args := append([]string{"show", "--format=", kind, "-z"}, diffArgs...)
		return g.run(ctx, root, append(args, hash, "--")...)
	}
	status, err := show("--name-status")
	if err != nil {
		return nil, err
	}
	counts, err := show("--numstat")
	if err != nil {
		return nil, err
	}
	return parseFileChanges(status, counts), nil
}

func validBranchName(name string) bool {
	if !branchRE.MatchString(name) {
		return false
	}
	if strings.Contains(name, "..") || strings.Contains(name, "@{") ||
		strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") ||
		strings.HasSuffix(name, ".lock") || strings.Contains(name, "//") {
		return false
	}
	return true
}

// SwitchBranch checks out an existing local branch in dir's repository.
// When uncommitted changes block the switch, it returns an error wrapping
// ErrDirtyCheckout so the UI can offer Smart Checkout (auto-stash).
func (g Git) SwitchBranch(ctx context.Context, dir, branch string) error {
	if !validBranchName(branch) {
		return ErrBadBranchName
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "checkout", branch, "--")
	if err != nil && isDirtyCheckoutError(err) {
		return fmt.Errorf("%w: %v", ErrDirtyCheckout, err)
	}
	return err
}

func isDirtyCheckoutError(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "overwritten by checkout") ||
		strings.Contains(msg, "overwritten by switching") ||
		strings.Contains(msg, "commit your changes or stash them") ||
		strings.Contains(msg, "local changes to the following files") ||
		strings.Contains(msg, "untracked working tree files would be overwritten")
}

// SmartSwitchBranch stashes local (tracked + untracked) changes, switches to
// branch, and optionally pops the stash back onto the target branch (like
// IntelliJ IDEA Smart Checkout / lazygit Auto-Stash). If popping hits a merge
// conflict, git keeps the stash entry and SmartSwitchResult.PopConflict is true.
func (g Git) SmartSwitchBranch(ctx context.Context, dir, branch string, restoreStash bool) (SmartSwitchResult, error) {
	if !validBranchName(branch) {
		return SmartSwitchResult{}, ErrBadBranchName
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return SmartSwitchResult{}, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return SmartSwitchResult{}, err
	}
	stashGit := s.withEnv(
		"GIT_AUTHOR_NAME=agent-desk",
		"GIT_AUTHOR_EMAIL=agent-desk@local",
		"GIT_COMMITTER_NAME=agent-desk",
		"GIT_COMMITTER_EMAIL=agent-desk@local",
	)
	out, err := stashGit.run(ctx, root, "stash", "push", "--include-untracked", "-m", "agent-desk smart-checkout -> "+branch)
	if err != nil {
		return SmartSwitchResult{}, err
	}
	stashed := !strings.Contains(strings.ToLower(out), "no local changes to save")

	if _, err := s.run(ctx, root, "checkout", branch, "--"); err != nil {
		if stashed {
			_, _ = stashGit.run(ctx, root, "stash", "pop", "--quiet")
		}
		return SmartSwitchResult{}, err
	}
	res := SmartSwitchResult{Stashed: stashed}
	if stashed && restoreStash {
		if _, err := stashGit.run(ctx, root, "stash", "pop"); err != nil {
			res.PopConflict = true
		}
	}
	return res, nil
}

// CreateBranch creates a new local branch at HEAD and checks it out.
func (g Git) CreateBranch(ctx context.Context, dir, branch string) error {
	if !validBranchName(branch) {
		return ErrBadBranchName
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "checkout", "-b", branch)
	return err
}

// MergeBranch merges branch into the currently checked-out branch without
// opening an editor. Returns ErrMergeConflict when conflicts remain in the
// working tree so the user can abort or ask the agent to resolve them.
func (g Git) MergeBranch(ctx context.Context, dir, branch string) error {
	if !validBranchName(branch) {
		return ErrBadBranchName
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, root, "merge", "--no-edit", "--", branch)
	if err != nil {
		if _, mhErr := s.run(ctx, root, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); mhErr == nil {
			return ErrMergeConflict
		}
	}
	return err
}

// AbortMerge aborts an in-progress git merge, rebase, cherry-pick, or revert.
func (g Git) AbortMerge(ctx context.Context, dir string) error {
	return g.AbortGitOp(ctx, dir)
}

// LoadTree delegates to w.Git.LoadTree.
func (w *Worktrees) LoadTree(ctx context.Context, dir string, maxCommits int) (GitTree, error) {
	return w.Git.LoadTree(ctx, dir, maxCommits)
}

// CommitDetail delegates to w.Git.CommitDetail.
func (w *Worktrees) CommitDetail(ctx context.Context, dir, hash string) (CommitDetail, error) {
	return w.Git.CommitDetail(ctx, dir, hash)
}

// SwitchBranch delegates to w.Git.SwitchBranch.
func (w *Worktrees) SwitchBranch(ctx context.Context, dir, branch string) error {
	return w.Git.SwitchBranch(ctx, dir, branch)
}

// SmartSwitchBranch delegates to w.Git.SmartSwitchBranch.
func (w *Worktrees) SmartSwitchBranch(ctx context.Context, dir, branch string, restoreStash bool) (SmartSwitchResult, error) {
	return w.Git.SmartSwitchBranch(ctx, dir, branch, restoreStash)
}

// CreateBranch delegates to w.Git.CreateBranch.
func (w *Worktrees) CreateBranch(ctx context.Context, dir, branch string) error {
	return w.Git.CreateBranch(ctx, dir, branch)
}

// DeleteBranch resolves dir's repository root and safely deletes a merged branch.
func (w *Worktrees) DeleteBranch(ctx context.Context, dir, branch string) error {
	root, err := w.Git.Root(ctx, dir)
	if err != nil {
		return err
	}
	return w.Git.DeleteBranch(ctx, root, branch)
}

// MergeBranch delegates to w.Git.MergeBranch.
func (w *Worktrees) MergeBranch(ctx context.Context, dir, branch string) error {
	return w.Git.MergeBranch(ctx, dir, branch)
}

// AbortMerge delegates to w.Git.AbortMerge.
func (w *Worktrees) AbortMerge(ctx context.Context, dir string) error {
	return w.Git.AbortMerge(ctx, dir)
}
