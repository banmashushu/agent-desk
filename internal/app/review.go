package app

import (
	"context"
	"errors"
	"fmt"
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

type reviewPatcher interface {
	ReviewPatch(ctx context.Context, dir, base string) ([]byte, string, error)
}

// DelegateReview hands reviewer an independent review of what sessionID
// changed, as its Changes panel shows it: the patch, fixed in a read-only
// file when the review is asked for, and the two commits that hold it in
// the reviewer's own worktree. The parent's conversation does not go with
// it: the review is of the code, and goes to another agent's service.
func (d *Desk) DelegateReview(sessionID string, reviewer agent.Provider) error {
	if d.delegator == nil {
		return ErrNoOrchestration
	}
	patcher, ok := d.worktrees.(reviewPatcher)
	if !ok {
		return errors.New("app: git is not available")
	}
	s, ok := d.findSession(sessionID)
	if !ok {
		return fmt.Errorf("%w: %q", agent.ErrUnknownSession, sessionID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeTimeout)
	defer cancel()
	patch, base, err := patcher.ReviewPatch(ctx, s.Cwd, s.Base)
	path := ""
	switch {
	case errors.Is(err, gitx.ErrPatchTooLarge) && base != "":
		// Too large for one file: the commits in the reviewer's worktree
		// still hold all of it.
		patch = nil
	case err != nil:
		return err
	case len(patch) == 0:
		return ErrNothingToMerge
	default:
		if path, err = writeReadOnly("agent-desk-review-", "changes.diff", patch); err != nil {
			return err
		}
	}
	prompt := reviewPrompt(patch, path, base)
	_, err = d.delegator.Delegate(sessionID, orchestrator.CreateRequest{
		Agent: string(reviewer), Prompt: prompt, Title: "Review · " + providerTitle(reviewer),
		CarryDirty: true, NoContext: true,
	})
	return err
}

// reviewPrompt asks for a review of patch, kept at path, measured from
// commit base.
func reviewPrompt(patch []byte, path, base string) string {
	var b strings.Builder
	if path == "" {
		fmt.Fprintf(&b, "Please perform an independent, thorough code review of a fixed set of changes, measured from commit %s, tracked edits and new untracked files alike. "+
			"They are too large for one patch file; review them in the order `git diff --stat %s HEAD` lists the files, and say which files you could not review in full.\n\n", base, base)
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
	fmt.Fprintf(&b, "Your worktree starts on a commit that already holds these changes, so a plain `git diff` shows nothing: "+
		"run `git diff %s HEAD` (or `git diff --stat %s HEAD` first) to see the same changes in place, with the surrounding code. "+
		"Review those changes only.\n\n", base, base)
	if path != "" && len(patch) <= maxInlineReview {
		b.WriteString("The patch:\n```diff\n")
		b.Write(patch)
		b.WriteString("\n```\n\n")
	}
	b.WriteString("Report any bugs, edge cases, race conditions, security issues, or regressions with exact `file:line` references, severity (P0/P1/P2), and concise fix recommendations. Do not modify files.")
	return b.String()
}
