package gitx

import (
	"context"
	"strings"
)

// PushCommit summarizes one local commit that Push will send to the remote.
type PushCommit struct {
	Hash    string
	Subject string
	Author  string
	RelDate string
}

// PushPreview lists the destination, outgoing commits, and aggregated changed
// files that pushing the checked-out branch would send.
type PushPreview struct {
	Branch    string
	Target    string
	NewBranch bool
	Commits   []PushCommit
	Files     []FileChange
}

// PushPreview computes the commits and changed files that Push(ctx, dir) would
// send for the currently checked-out branch.
func (g Git) PushPreview(ctx context.Context, dir string) (PushPreview, error) {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return PushPreview{}, err
	}
	s, err := g.sealed(ctx, root)
	if err != nil {
		return PushPreview{}, err
	}
	out, err := s.run(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	branch := strings.TrimSpace(out)
	if err != nil || !validBranchName(branch) {
		return PushPreview{}, ErrBadBranchName
	}

	preview := PushPreview{Branch: branch}

	// Determine the remote tracking ref if configured; otherwise fall back to
	// merge-base against the remote default branch for a new branch push.
	var baseRef string
	if up, uerr := s.run(ctx, root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); uerr == nil && strings.TrimSpace(up) != "" {
		preview.Target = strings.TrimSpace(up)
		baseRef = preview.Target
	} else {
		preview.NewBranch = true
		remote := s.pushRemote(ctx, root, branch)
		if remote == "" {
			remote = "origin"
		}
		preview.Target = remote + "/" + branch
		// Find merge-base with origin/HEAD, origin/main, or origin/master so new
		// branches preview only the commits and files unique to this branch.
		for _, cand := range []string{remote + "/HEAD", remote + "/main", remote + "/master"} {
			if mb, merr := s.run(ctx, root, "merge-base", cand, "HEAD"); merr == nil && strings.TrimSpace(mb) != "" {
				baseRef = strings.TrimSpace(mb)
				break
			}
		}
	}

	// List outgoing commits.
	logRange := "HEAD"
	if baseRef != "" {
		logRange = baseRef + "..HEAD"
	}
	logRaw, err := s.run(ctx, root, "log", "-n", "50", "--format=%h\x1f%s\x1f%an\x1f%cr", logRange)
	if err == nil && strings.TrimSpace(logRaw) != "" {
		for _, line := range strings.Split(strings.TrimRight(logRaw, "\n"), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\x1f", 4)
			if len(parts) < 4 {
				continue
			}
			preview.Commits = append(preview.Commits, PushCommit{
				Hash:    parts[0],
				Subject: parts[1],
				Author:  parts[2],
				RelDate: parts[3],
			})
		}
	}

	// List aggregated files changed across all outgoing commits.
	if len(preview.Commits) > 0 {
		var statusOut, numstatOut string
		if baseRef != "" {
			diffCall := func(kind string) (string, error) {
				args := append([]string{"diff", kind, "-z"}, diffArgs...)
				return s.run(ctx, root, append(args, baseRef+"..HEAD", "--")...)
			}
			statusOut, _ = diffCall("--name-status")
			numstatOut, _ = diffCall("--numstat")
		} else {
			// Initial branch with no remote base yet: diff against empty tree.
			const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
			diffCall := func(kind string) (string, error) {
				args := append([]string{"diff", kind, "-z"}, diffArgs...)
				return s.run(ctx, root, append(args, emptyTree, "HEAD", "--")...)
			}
			statusOut, _ = diffCall("--name-status")
			numstatOut, _ = diffCall("--numstat")
		}
		if statusOut != "" {
			preview.Files = parseFileChanges(statusOut, numstatOut)
		}
	}
	return preview, nil
}

// PushPreview delegates to w.Git.PushPreview.
func (w *Worktrees) PushPreview(ctx context.Context, dir string) (PushPreview, error) {
	return w.Git.PushPreview(ctx, dir)
}
