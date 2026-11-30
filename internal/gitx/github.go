package gitx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"agent-desk/internal/proc"
)

// GitHubIssue is an open issue fetched from the repository via `gh issue list`.
type GitHubIssue struct {
	Number    int
	Title     string
	Body      string
	State     string
	URL       string
	Author    string
	Labels    []string
	UpdatedAt string
}

// PRReviewComment is an inline code review comment on a GitHub Pull Request.
type PRReviewComment struct {
	ID       int64
	Path     string
	Line     int
	Body     string
	Author   string
	DiffHunk string
	URL      string
}

// PRContext holds the current branch's pull request metadata and inline review
// comments. Number == 0 means no PR exists for the current branch.
type PRContext struct {
	Number         int
	Title          string
	URL            string
	State          string
	BaseRef        string
	HeadRef        string
	ReviewComments []PRReviewComment
	// CommentsFailed is set when the PR was read but its comments were
	// not: none listed is then no news.
	CommentsFailed bool
}

func (g Git) runGH(ctx context.Context, root string, args ...string) ([]byte, error) {
	env := g.Env
	if env == nil {
		env = proc.CleanEnv(os.Environ())
	}
	ghPath, err := proc.LookPath("gh", envPathValue(env))
	if err != nil {
		return nil, ErrNoGH
	}
	out, _, err := proc.OutputLimited(ctx, proc.Spec{
		Path: ghPath,
		Args: args,
		Dir:  root,
		Env:  append(slices.Clone(env), "GH_PROMPT_DISABLED=1"),
	}, maxOutput)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			msg := strings.TrimSpace(string(exit.Stderr))
			if msg != "" {
				line, _, _ := strings.Cut(msg, "\n")
				return nil, fmt.Errorf("gitx: gh %s: %s", args[0], line)
			}
		}
		return nil, fmt.Errorf("gitx: gh %s: %w", args[0], err)
	}
	return out, nil
}

// ListIssues lists open GitHub issues for dir's repository via `gh issue list`.
func (g Git) ListIssues(ctx context.Context, dir string, limit int) ([]GitHubIssue, error) {
	if limit <= 0 {
		limit = 30
	}
	root, err := g.Root(ctx, dir)
	if err != nil {
		return nil, err
	}
	raw, err := g.runGH(ctx, root, "issue", "list",
		"--state", "open",
		"--limit", strconv.Itoa(limit),
		"--json", "number,title,body,state,url,author,labels,updatedAt",
	)
	if err != nil {
		return nil, err
	}
	var wire []struct {
		Number    int    `json:"number"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		State     string `json:"state"`
		URL       string `json:"url"`
		UpdatedAt string `json:"updatedAt"`
		Author    struct {
			Login string `json:"login"`
		} `json:"author"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("gitx: decode gh issues: %w", err)
	}
	out := make([]GitHubIssue, 0, len(wire))
	for _, item := range wire {
		labels := make([]string, 0, len(item.Labels))
		for _, lb := range item.Labels {
			if lb.Name != "" {
				labels = append(labels, lb.Name)
			}
		}
		out = append(out, GitHubIssue{
			Number:    item.Number,
			Title:     item.Title,
			Body:      item.Body,
			State:     item.State,
			URL:       item.URL,
			Author:    item.Author.Login,
			Labels:    labels,
			UpdatedAt: item.UpdatedAt,
		})
	}
	return out, nil
}

// CurrentPRReview fetches the pull request associated with dir's checked-out
// branch and its inline code review comments via `gh`. Returns zero PRContext
// with nil error when no pull request exists for the current branch.
func (g Git) CurrentPRReview(ctx context.Context, dir string) (PRContext, error) {
	root, err := g.Root(ctx, dir)
	if err != nil {
		return PRContext{}, err
	}
	raw, err := g.runGH(ctx, root, "pr", "view", "--json", "number,title,url,state,baseRefName,headRefName")
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "no pull requests found") || strings.Contains(lower, "could not find pull request") {
			return PRContext{}, nil
		}
		return PRContext{}, err
	}
	var pr struct {
		Number      int    `json:"number"`
		Title       string `json:"title"`
		URL         string `json:"url"`
		State       string `json:"state"`
		BaseRefName string `json:"baseRefName"`
		HeadRefName string `json:"headRefName"`
	}
	if err := json.Unmarshal(raw, &pr); err != nil {
		return PRContext{}, fmt.Errorf("gitx: decode gh pr: %w", err)
	}
	res := PRContext{
		Number:  pr.Number,
		Title:   pr.Title,
		URL:     pr.URL,
		State:   pr.State,
		BaseRef: pr.BaseRefName,
		HeadRef: pr.HeadRefName,
	}
	if pr.Number <= 0 {
		return res, nil
	}
	endpoint := fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/comments", pr.Number)
	cRaw, err := g.runGH(ctx, root, "api", endpoint)
	if err != nil {
		res.CommentsFailed = true
		return res, nil
	}
	var comments []struct {
		ID           int64  `json:"id"`
		Path         string `json:"path"`
		Line         int    `json:"line"`
		OriginalLine int    `json:"original_line"`
		Body         string `json:"body"`
		DiffHunk     string `json:"diff_hunk"`
		HTMLURL      string `json:"html_url"`
		User         struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if json.Unmarshal(cRaw, &comments) != nil {
		res.CommentsFailed = true
	} else {
		for _, cm := range comments {
			if strings.TrimSpace(cm.Body) == "" {
				continue
			}
			line := cm.Line
			if line == 0 {
				line = cm.OriginalLine
			}
			res.ReviewComments = append(res.ReviewComments, PRReviewComment{
				ID:       cm.ID,
				Path:     cm.Path,
				Line:     line,
				Body:     strings.TrimSpace(cm.Body),
				Author:   cm.User.Login,
				DiffHunk: cm.DiffHunk,
				URL:      cm.HTMLURL,
			})
		}
	}
	return res, nil
}

// ListIssues delegates to w.Git.ListIssues.
func (w *Worktrees) ListIssues(ctx context.Context, dir string, limit int) ([]GitHubIssue, error) {
	return w.Git.ListIssues(ctx, dir, limit)
}

// CurrentPRReview delegates to w.Git.CurrentPRReview.
func (w *Worktrees) CurrentPRReview(ctx context.Context, dir string) (PRContext, error) {
	return w.Git.CurrentPRReview(ctx, dir)
}
