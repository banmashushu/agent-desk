package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/gitx"
	"agent-desk/internal/orchestrator"
)

// maxInlineReview bounds the patch written into a review task itself; the
// whole patch is always in its file.
const maxInlineReview = 16 << 10

// maxReviewFiles bounds the files a review task lists by name.
const maxReviewFiles = 25

type reviewSnapshotter interface {
	ReviewSnapshot(ctx context.Context, dir, base string) (gitx.ReviewInput, error)
}

// DelegateReview hands reviewer an independent review of what sessionID
// changed, as its Changes panel shows it. The changes are frozen first, as
// a commit of the working state: the patch file, the file list and the
// reviewer's worktree are all made from that commit, so an editor saving a
// file meanwhile changes none of them. The parent's conversation does not
// go with it: the review is of the code, and goes to another agent's
// service. A review that does not start leaves no patch file behind; one
// that does keeps it, read-only, for its reviewer, until it is a week old
// (see writeReadOnly).
func (d *Desk) DelegateReview(sessionID string, reviewer agent.Provider) error {
	if d.delegator == nil {
		return ErrNoOrchestration
	}
	snap, ok := d.worktrees.(reviewSnapshotter)
	if !ok {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	in, err := snap.ReviewSnapshot(ctx, s.Cwd, s.Base)
	if err != nil {
		return err
	}
	if in.Commit == in.Base {
		return ErrNothingToMerge
	}
	path := ""
	if in.Patch != nil {
		if len(in.Patch) == 0 {
			return ErrNothingToMerge
		}
		if path, err = writeReadOnly(reviewPrefix, "changes.diff", in.Patch); err != nil {
			return err
		}
	}
	_, err = d.delegator.Delegate(sessionID, orchestrator.CreateRequest{
		Agent: string(reviewer), Prompt: reviewPrompt(in, path), Title: "Review · " + providerTitle(reviewer),
		NoContext: true, StartAt: in.Commit,
	})
	if err != nil && path != "" {
		_ = os.RemoveAll(filepath.Dir(path))
	}
	return err
}

// reviewPrompt asks for a review of in, whose patch is kept at path.
func reviewPrompt(in gitx.ReviewInput, path string) string {
	patch, base, commit := in.Patch, in.Base, in.Commit
	var b strings.Builder
	if path == "" {
		fmt.Fprintf(&b, "Please perform an independent, thorough code review of a fixed set of changes, measured from commit %s, tracked edits and new untracked files alike. "+
			"They are too large for one patch file; review them in the order `git diff --stat %s %s` lists the files, and say which files you could not review in full.\n\n", base, base, commit)
	} else {
		files := gitx.PatchFiles(patch)
		fmt.Fprintf(&b, "Please perform an independent, thorough code review of a fixed set of changes: %d files, measured from commit %s, tracked edits and new untracked files alike.\n\n", len(files), base)
		b.WriteString("Changed files:\n")
		for i, f := range files {
			if i >= maxReviewFiles {
				fmt.Fprintf(&b, "... (+%d more files)\n", len(files)-i)
				break
			}
			fmt.Fprintf(&b, "- %s\n", f)
		}
		fmt.Fprintf(&b, "\nThe complete patch under review is the read-only file %s (%d bytes). ", path, len(patch))
	}
	fmt.Fprintf(&b, "Your worktree starts on commit %s, which holds exactly these changes, so a plain `git diff` shows nothing: "+
		"run `git diff %s %s` (or `git diff --stat %s %s` first) to see the same changes in place, with the surrounding code. "+
		"Review those changes only.\n\n", commit, base, commit, base, commit)
	if path != "" && len(patch) <= maxInlineReview {
		b.WriteString("The patch:\n```diff\n")
		b.Write(patch)
		b.WriteString("\n```\n\n")
	}
	b.WriteString("Report any bugs, edge cases, race conditions, security issues, or regressions with exact `file:line` references, severity (P0/P1/P2), and concise fix recommendations. Do not modify files.")
	return b.String()
}
