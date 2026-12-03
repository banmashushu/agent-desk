package gitx

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const maxCILogChars = 16000

// CIRun represents a GitHub Actions workflow run fetched via `gh run list`.
type CIRun struct {
	DatabaseID   int64  `json:"databaseId"`
	Name         string `json:"name"`
	WorkflowName string `json:"workflowName"`
	HeadBranch   string `json:"headBranch"`
	HeadSHA      string `json:"headSha"`
	Event        string `json:"event"`
	Status       string `json:"status"`     // queued, in_progress, completed
	Conclusion   string `json:"conclusion"` // success, failure, cancelled, skipped, ...
	URL          string `json:"url"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
}

// Failed reports whether the CI run completed with a failure conclusion.
func (r CIRun) Failed() bool {
	switch strings.ToLower(r.Conclusion) {
	case "failure", "timed_out", "startup_failure", "action_required":
		return true
	default:
		return false
	}
}

// ShortSHA returns up to the first 7 characters of HeadSHA.
func (r CIRun) ShortSHA() string {
	if len(r.HeadSHA) > 7 {
		return r.HeadSHA[:7]
	}
	return r.HeadSHA
}

// ListCIRuns lists recent GitHub Actions runs for dir's repository via `gh run list`.
// When branch is non-empty, results are filtered to that branch.
func (g Git) ListCIRuns(ctx context.Context, dir, branch string, limit int) ([]CIRun, error) {
	if limit <= 0 {
		limit = 20
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	args := []string{
		"run", "list",
		"--limit", strconv.Itoa(limit),
		"--json", "databaseId,name,workflowName,headBranch,headSha,event,status,conclusion,url,createdAt,updatedAt",
	}
	if b := strings.TrimSpace(branch); b != "" {
		args = append(args, "--branch", b)
	}
	raw, err := g.runGH(ctx, root, args...)
	if err != nil {
		return nil, err
	}
	return decodeCIRuns(raw)
}

func decodeCIRuns(raw []byte) ([]CIRun, error) {
	var runs []CIRun
	if err := json.Unmarshal(raw, &runs); err != nil {
		return nil, fmt.Errorf("gitx: decode gh runs: %w", err)
	}
	return runs, nil
}

// FailedCILogs fetches the failed job logs for runID via `gh run view --log-failed`,
// returning a trimmed tail bounded to maxCILogChars so prompts remain focused.
func (g Git) FailedCILogs(ctx context.Context, dir string, runID int64) (string, error) {
	if runID <= 0 {
		return "", fmt.Errorf("gitx: invalid CI run id %d", runID)
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return "", err
	}
	raw, err := g.runGH(ctx, root, "run", "view", strconv.FormatInt(runID, 10), "--log-failed")
	if err != nil {
		return "", err
	}
	return trimCILogTail(string(raw), maxCILogChars), nil
}

func trimCILogTail(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if maxChars <= 0 || len(s) <= maxChars {
		return s
	}
	tail := s[len(s)-maxChars:]
	if idx := strings.IndexByte(tail, '\n'); idx >= 0 && idx < 400 {
		tail = tail[idx+1:]
	}
	return "… (earlier CI logs truncated)\n" + strings.TrimSpace(tail)
}

// AutoDraftPR inspects recent commits and diff statistics on the current branch
// to generate a clean starter PR title and Markdown body.
func (g Git) AutoDraftPR(ctx context.Context, dir string) (string, string, error) {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return "", "", err
	}
	baseRef := g.detectBaseRef(ctx, root)
	rangeSpec := "HEAD~5..HEAD"
	if baseRef != "" {
		rangeSpec = baseRef + "..HEAD"
	}

	logOut, err := g.run(ctx, root, "log", "--no-merges", "--pretty=format:%s", "-n", "20", rangeSpec)
	if err != nil || strings.TrimSpace(string(logOut)) == "" {
		logOut, _ = g.run(ctx, root, "log", "--no-merges", "--pretty=format:%s", "-n", "10")
	}
	var commits []string
	for _, line := range strings.Split(strings.TrimSpace(string(logOut)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			commits = append(commits, line)
		}
	}

	var diffStat string
	if baseRef != "" {
		if out, err := g.run(ctx, root, "diff", "--stat", baseRef+"...HEAD"); err == nil {
			diffStat = strings.TrimSpace(string(out))
		}
	}
	if diffStat == "" {
		if out, err := g.run(ctx, root, "diff", "--stat", "HEAD"); err == nil {
			diffStat = strings.TrimSpace(string(out))
		}
	}

	title := ""
	if len(commits) > 0 {
		title = commits[0]
	} else if br, err := g.run(ctx, root, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		title = strings.TrimSpace(string(br))
	}

	var b strings.Builder
	b.WriteString("## Summary\n")
	if len(commits) > 0 {
		for _, cm := range commits {
			b.WriteString("- ")
			b.WriteString(cm)
			b.WriteByte('\n')
		}
	} else {
		b.WriteString("- Describe the changes in this pull request.\n")
	}
	if diffStat != "" {
		b.WriteString("\n## Changed Files\n```\n")
		b.WriteString(diffStat)
		b.WriteString("\n```\n")
	}
	return title, strings.TrimSpace(b.String()), nil
}

func (g Git) detectBaseRef(ctx context.Context, root string) string {
	for _, ref := range []string{"origin/main", "origin/master", "main", "master"} {
		if _, err := g.run(ctx, root, "rev-parse", "--verify", "--quiet", ref); err == nil {
			return ref
		}
	}
	return ""
}

// ListCIRuns delegates to w.Git.ListCIRuns.
func (w *Worktrees) ListCIRuns(ctx context.Context, dir, branch string, limit int) ([]CIRun, error) {
	return w.Git.ListCIRuns(ctx, dir, branch, limit)
}

// FailedCILogs delegates to w.Git.FailedCILogs.
func (w *Worktrees) FailedCILogs(ctx context.Context, dir string, runID int64) (string, error) {
	return w.Git.FailedCILogs(ctx, dir, runID)
}

// AutoDraftPR delegates to w.Git.AutoDraftPR.
func (w *Worktrees) AutoDraftPR(ctx context.Context, dir string) (string, string, error) {
	return w.Git.AutoDraftPR(ctx, dir)
}
