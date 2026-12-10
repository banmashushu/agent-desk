package view

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/gitx"
	"agent-desk/internal/tasks"
	"agent-desk/locales"
)

type (
	ghIssueKey   int
	ghCommentKey int64
	ghCIRunKey   int64
)

type githubDialogState struct {
	open      bool
	sessionID string
	tab       int // 0 = Issues, 1 = PR Review Comments, 2 = CI Runs
	loading   bool
	creating  bool
	fixingCI  int64
	noGH      bool
	problem   string
	// prFailed is set when the pull request could not be read, though the
	// issues could.
	prFailed bool
	query    string
	issues   []gitx.GitHubIssue
	pr       gitx.PRContext
	ciRuns   []gitx.CIRun
	selected map[int64]bool
}

// OpenGitHub opens the GitHub Issues & PR Review Comments modal for the
// selected session.
func (m *Model) OpenGitHub() {
	s, ok := m.Selected()
	if !ok {
		return
	}
	m.github = githubDialogState{
		open:      true,
		sessionID: s.ID,
		loading:   true,
		selected:  map[int64]bool{},
	}
	m.reloadGitHub(s.ID)
}

func (m *Model) reloadGitHub(sessionID string) {
	m.github.loading = true
	m.github.problem = ""
	m.github.noGH = false
	apply := func(issues []gitx.GitHubIssue, iErr error, pr gitx.PRContext, pErr error, ciRuns []gitx.CIRun, cErr error) {
		if !m.github.open || m.github.sessionID != sessionID {
			return
		}
		m.github.loading = false
		if errors.Is(iErr, gitx.ErrNoGH) || errors.Is(pErr, gitx.ErrNoGH) || errors.Is(cErr, gitx.ErrNoGH) {
			m.github.noGH = true
			return
		}
		if iErr != nil && pErr != nil && cErr != nil {
			m.github.problem = iErr.Error()
			return
		}
		if pErr != nil {
			slog.Warn("reading the pull request failed", "error", pErr)
		}
		m.github.prFailed = pErr != nil
		m.github.issues = issues
		m.github.pr = pr
		m.github.ciRuns = ciRuns
		m.github.selected = map[int64]bool{}
		for _, cm := range pr.ReviewComments {
			m.github.selected[cm.ID] = true
		}
		// If current branch has PR review comments and no issues, land directly on PR tab.
		if len(issues) == 0 && len(pr.ReviewComments) > 0 {
			m.github.tab = 1
		}
	}
	if m.post == nil {
		issues, iErr := m.core.ListGitHubIssues(sessionID)
		pr, pErr := m.core.CurrentPRReview(sessionID)
		ciRuns, cErr := m.core.ListCIRuns(sessionID)
		apply(issues, iErr, pr, pErr, ciRuns, cErr)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		issues, iErr := core.ListGitHubIssues(sessionID)
		pr, pErr := core.CurrentPRReview(sessionID)
		ciRuns, cErr := core.ListCIRuns(sessionID)
		post(func() { apply(issues, iErr, pr, pErr, ciRuns, cErr) })
	})
}

func (m *Model) githubModal(c *ui.Context, tk *theme.Tokens) {
	s, ok := m.Selected()
	if !ok {
		closedDialog(c, &m.github.open)
		return
	}
	modalW, modalH := responsiveModalSize(c, 860, 560)
	if modalW > 960 {
		modalW = 960
	}
	feedback.Modal(c, &m.github.open, feedback.ModalProps{
		Title:    locales.GhTitle(),
		Width:    modalW,
		NoFooter: true,
	}, func() {
		ui.Column(c).Height(modalH).Gap(10).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				action.Segmented(c, &m.github.tab, []string{
					fmt.Sprintf("%s (%d)", locales.GhTabIssues(), len(m.github.issues)),
					fmt.Sprintf("%s (%d)", locales.GhTabPRComments(), len(m.github.pr.ReviewComments)),
					fmt.Sprintf("%s (%d)", locales.GhTabCI(), len(m.github.ciRuns)),
				}, action.SegmentedProps{Size: theme.Small})
				ui.Spacer(c)
				if action.ActionIcon(c, lucide.RefreshCw(), small(locales.ChangesRefresh())).Disabled(m.github.loading).Clicked() {
					m.reloadGitHub(s.ID)
				}
			})

			if m.github.noGH {
				ui.Text(c, locales.GhNoGH()).TextColor(tk.WarningText)
				return
			}
			if m.github.problem != "" {
				ui.Text(c, m.github.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			}
			if m.github.loading && len(m.github.issues) == 0 && m.github.pr.Number == 0 {
				ui.Text(c, locales.GhLoading()).TextColor(tk.TextDescription)
				return
			}

			switch m.github.tab {
			case 0:
				m.githubIssuesTab(c, tk, s)
			case 1:
				m.githubPRCommentsTab(c, tk, s)
			default:
				m.githubCIRunsTab(c, tk, s)
			}
		})
	})
}

func (m *Model) githubIssuesTab(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	field.Input(c, &m.github.query, field.InputProps{
		Placeholder: locales.GhFilterIssues(),
		Size:        theme.Small,
		Variant:     field.InputFilled,
		Prefix:      lucide.Search(),
	}).Label(locales.GhFilterIssues())

	q := strings.ToLower(strings.TrimSpace(m.github.query))
	ui.Scroll(c).Grow(1).Basis(0).Gap(8).Children(func() {
		shown := 0
		for _, issue := range m.github.issues {
			if q != "" &&
				!strings.Contains(strings.ToLower(issue.Title), q) &&
				!strings.Contains(strconv.Itoa(issue.Number), q) &&
				!strings.Contains(strings.ToLower(issue.Body), q) {
				continue
			}
			shown++
			m.githubIssueCard(c, tk, s, issue)
		}
		if shown == 0 {
			ui.Text(c, locales.GhNoIssues()).TextColor(tk.TextDescription)
		}
	})
}

func (m *Model) githubIssueCard(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, issue gitx.GitHubIssue) {
	ui.Column(c.Key(ghIssueKey(issue.Number))).Padding(10, 12).Gap(6).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.CircleDot()).FontSize(13).TextColor(tk.SuccessText).Shrink(0)
			ui.Text(c, fmt.Sprintf("#%d", issue.Number)).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, issue.Title).Grow(1).MinWidth(0).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
			for _, lb := range issue.Labels {
				display.Tag(c, lb, display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if issue.URL != "" {
				if action.ActionIcon(c, lucide.ExternalLink(), small(issue.URL)).Clicked() {
					_ = mygo.Shell.OpenExternal(issue.URL)
				}
			}
		})
		if body := strings.TrimSpace(issue.Body); body != "" {
			if r := []rune(body); len(r) > 220 {
				body = string(r[:220]) + "…"
			}
			ui.Text(c, body).FontSize(12).TextColor(tk.TextSecondary)
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if issue.Author != "" {
				ui.Text(c, "@"+issue.Author).FontSize(11).TextColor(tk.TextDescription)
			}
			ui.Spacer(c)
			if action.Button(c, locales.GhAddToTaskBoard(), action.ButtonProps{Size: theme.Small}).
				Label(locales.GhAddToTaskBoard() + " #" + strconv.Itoa(issue.Number)).Clicked() {
				m.importIssueToTaskBoard(s, issue)
			}
			if action.Button(c, locales.GhSendToCurrent(), action.ButtonProps{Size: theme.Small}).
				Label(locales.GhSendToCurrent() + " #" + strconv.Itoa(issue.Number)).Clicked() {
				m.sendIssueToSession(s.ID, issue)
			}
			if action.Button(c, locales.GhFixInWorktree(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).
				Label(locales.GhFixInWorktree() + " #" + strconv.Itoa(issue.Number)).Disabled(m.github.creating).Clicked() {
				m.startIssueWorktreeSession(s, issue)
			}
		})
	})
}

func (m *Model) githubPRCommentsTab(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	pr := m.github.pr
	if m.github.prFailed {
		m.githubRetry(c, tk, locales.GhPRLoadFailed())
		return
	}
	if pr.Number == 0 {
		ui.Text(c, locales.GhNoPR()).TextColor(tk.TextDescription)
		return
	}
	ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Radius(tk.BorderRadius).
		Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
		ui.Icon(c, lucide.GitPullRequest()).FontSize(14).TextColor(tk.SuccessText).Shrink(0)
		ui.Text(c, fmt.Sprintf("#%d", pr.Number)).Font("monospace").FontSize(12).FontWeight(600).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, pr.Title).Grow(1).MinWidth(0).FontWeight(600).TextColor(tk.Text).SingleLine()
		if pr.BaseRef != "" && pr.HeadRef != "" {
			display.Tag(c, pr.BaseRef+" ← "+pr.HeadRef, display.TagProps{Size: theme.Small}).Shrink(0)
		}
		if pr.URL != "" {
			if action.ActionIcon(c, lucide.ExternalLink(), small(pr.URL)).Clicked() {
				_ = mygo.Shell.OpenExternal(pr.URL)
			}
		}
	})

	if len(pr.ReviewComments) == 0 && pr.CommentsFailed {
		m.githubRetry(c, tk, locales.GhCommentsLoadFailed())
		return
	}
	if len(pr.ReviewComments) == 0 {
		ui.Text(c, locales.GhNoPRComments()).TextColor(tk.TextDescription)
		return
	}

	selectedCount := 0
	for _, cm := range pr.ReviewComments {
		if m.github.selected[cm.ID] {
			selectedCount++
		}
	}

	ui.Scroll(c).Grow(1).Basis(0).Gap(8).Children(func() {
		for _, cm := range pr.ReviewComments {
			checked := m.github.selected[cm.ID]
			ui.Column(c.Key(ghCommentKey(cm.ID))).Padding(10, 12).Gap(6).
				Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					loc := cm.Path
					if cm.Line > 0 {
						loc += ":" + strconv.Itoa(cm.Line)
					}
					choice.Checkbox(c, &checked, loc, choice.CheckboxProps{})
					m.github.selected[cm.ID] = checked
					ui.Spacer(c)
					if cm.Author != "" {
						ui.Text(c, "@"+cm.Author).FontSize(11).TextColor(tk.TextDescription).Shrink(0)
					}
				})
				if hunk := tailLines(cm.DiffHunk, 4); hunk != "" {
					ui.Text(c, hunk).Font("monospace").FontSize(11).TextColor(tk.TextDescription).
						Padding(4, 8).Radius(tk.BorderRadiusSM).Background(tk.BgElevated)
				}
				ui.Text(c, cm.Body).FontSize(12).TextColor(tk.Text).Selectable()
			})
		}
	})

	ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
		if action.Button(c, locales.GhFixSelectedComments(strconv.Itoa(selectedCount)), action.ButtonProps{Variant: action.Primary}).
			Disabled(selectedCount == 0).Clicked() {
			m.sendPRCommentsToSession(s.ID, pr)
		}
	})
}

func formatIssuePrompt(issue gitx.GitHubIssue) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Please investigate and fix GitHub Issue #%d: %s\n", issue.Number, issue.Title)
	if issue.URL != "" {
		fmt.Fprintf(&b, "URL: %s\n", issue.URL)
	}
	if len(issue.Labels) > 0 {
		fmt.Fprintf(&b, "Labels: %s\n", strings.Join(issue.Labels, ", "))
	}
	if body := strings.TrimSpace(issue.Body); body != "" {
		fmt.Fprintf(&b, "\n### Issue Description\n%s\n", body)
	}
	fmt.Fprintf(&b, "\nImplement the fix cleanly, add/update tests to verify it, and note `Fixes #%d` for the PR.", issue.Number)
	return b.String()
}

func (m *Model) importIssueToTaskBoard(s agent.Snapshot, issue gitx.GitHubIssue) {
	proj := projectOf(s)
	if proj == "" {
		proj = m.home
	}
	for _, existing := range m.taskStore().List() {
		if existing.IssueNumber == issue.Number && existing.ProjectDir == proj && existing.Status != tasks.StatusDone {
			m.toast(feedback.ToastProps{
				Title: locales.GhIssueAlreadyOnBoard(strconv.Itoa(issue.Number)),
				Type:  feedback.ToastInfo,
			})
			return
		}
	}
	desc := strings.TrimSpace(issue.Body)
	if u := strings.TrimSpace(issue.URL); u != "" {
		if desc != "" {
			desc += "\n\n" + u
		} else {
			desc = u
		}
	}
	_, _ = m.taskStore().Save(tasks.Task{
		Title:       fmt.Sprintf("#%d %s", issue.Number, issue.Title),
		Description: desc,
		ProjectDir:  proj,
		Provider:    s.Provider,
		IssueNumber: issue.Number,
		Worktree:    true,
		Status:      tasks.StatusTodo,
	})
	m.toast(feedback.ToastProps{
		Title: locales.GhIssueAddedToBoard(strconv.Itoa(issue.Number)),
		Type:  feedback.ToastSuccess,
	})
}

func (m *Model) sendIssueToSession(sessionID string, issue gitx.GitHubIssue) {
	prompt := formatIssuePrompt(issue)
	if err := m.core.Send(sessionID, prompt); err != nil {
		slog.Warn("sending github issue failed", "error", err)
		*m.draft(sessionID) = prompt
		m.focusComposer = true
	}
	m.github.open = false
	m.Refresh()
	m.toast(feedback.ToastProps{Title: locales.GhIssueStarted(strconv.Itoa(issue.Number)), Type: feedback.ToastSuccess})
}

func (m *Model) startIssueWorktreeSession(src agent.Snapshot, issue gitx.GitHubIssue) {
	if m.github.creating {
		return
	}
	var envVars []string
	if env, ok := m.environmentFor(projectOf(src)); ok {
		envVars = env.EnvList()
	}
	req := app.NewSessionRequest{
		Provider:   src.Provider,
		Cwd:        projectOf(src),
		Permission: src.Permission,
		Worktree:   true,
		Env:        envVars,
	}
	prompt := formatIssuePrompt(issue)
	finish := func(id string, err error) {
		m.github.creating = false
		if err != nil {
			slog.Warn("creating issue worktree session failed", "error", err)
			m.github.problem = createProblem(err)
			return
		}
		_ = m.core.Rename(id, fmt.Sprintf("#%d %s", issue.Number, issue.Title))
		if err := m.core.Send(id, prompt); err != nil {
			*m.draft(id) = prompt
		}
		m.github.open = false
		m.Refresh()
		m.Select(id)
		m.showSession()
		m.toast(feedback.ToastProps{Title: locales.GhIssueStarted(strconv.Itoa(issue.Number)), Type: feedback.ToastSuccess})
	}
	m.github.creating = true
	if m.post == nil {
		id, err := m.core.NewSession(req)
		finish(id, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		id, err := core.NewSession(req)
		post(func() { finish(id, err) })
	})
}

func (m *Model) sendPRCommentsToSession(sessionID string, pr gitx.PRContext) {
	var picked []gitx.PRReviewComment
	for _, cm := range pr.ReviewComments {
		if m.github.selected[cm.ID] {
			picked = append(picked, cm)
		}
	}
	if len(picked) == 0 {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Please address the following review comments from PR #%d (%s):\n", pr.Number, pr.Title)
	for i, cm := range picked {
		loc := cm.Path
		if cm.Line > 0 {
			loc += ":" + strconv.Itoa(cm.Line)
		}
		fmt.Fprintf(&b, "\n%d. `%s` (by @%s)\n", i+1, loc, cm.Author)
		if hunk := tailLines(cm.DiffHunk, 3); hunk != "" {
			fmt.Fprintf(&b, "```diff\n%s\n```\n", hunk)
		}
		fmt.Fprintf(&b, "%s\n", cm.Body)
	}
	b.WriteString("\nFix each item cleanly and run relevant tests to verify.")
	if err := m.core.Send(sessionID, b.String()); err != nil {
		slog.Warn("sending PR comments failed", "error", err)
		*m.draft(sessionID) = b.String()
		m.focusComposer = true
	}
	m.github.open = false
	m.Refresh()
	m.toast(feedback.ToastProps{Title: locales.GhCommentsSent(strconv.Itoa(len(picked))), Type: feedback.ToastSuccess})
}

func tailLines(text string, n int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	if len(lines) <= n {
		return text
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

// githubRetry says what could not be read, with a button to read it again.
func (m *Model) githubRetry(c *ui.Context, tk *theme.Tokens, problem string) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, problem).Grow(1).MinWidth(0).TextColor(tk.ErrorText)
		if action.Button(c, locales.GhRetry(), action.ButtonProps{Size: theme.Small}).Disabled(m.github.loading).Clicked() {
			m.reloadGitHub(m.github.sessionID)
		}
	})
}

func (m *Model) githubCIRunsTab(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if len(m.github.ciRuns) == 0 {
		ui.Text(c, locales.GhNoCIRuns()).TextColor(tk.TextDescription)
		return
	}
	ui.Scroll(c).Grow(1).Basis(0).Gap(8).Children(func() {
		for _, r := range m.github.ciRuns {
			run := r
			ui.Column(c.Key(ghCIRunKey(run.DatabaseID))).Padding(10, 12).Gap(6).
				Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					var tagLabel string
					var tagColor display.TagColor
					switch {
					case run.Failed():
						tagLabel = locales.GhCIFailed()
						tagColor = display.TagError
					case strings.EqualFold(run.Conclusion, "success"):
						tagLabel = locales.GhCIPassed()
						tagColor = display.TagSuccess
					default:
						tagLabel = locales.GhCIRunning()
						tagColor = display.TagProcessing
					}
					display.Tag(c, tagLabel, display.TagProps{Size: theme.Small, Color: tagColor}).Shrink(0)
					title := run.WorkflowName
					if title == "" {
						title = run.Name
					}
					ui.Text(c, title).Grow(1).MinWidth(0).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
					if run.HeadBranch != "" {
						display.Tag(c, run.HeadBranch, display.TagProps{Size: theme.Small}).Shrink(0)
					}
					if sha := run.ShortSHA(); sha != "" {
						ui.Text(c, sha).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Shrink(0)
					}
					if run.URL != "" {
						if action.ActionIcon(c, lucide.ExternalLink(), small(run.URL)).Clicked() {
							_ = mygo.Shell.OpenExternal(run.URL)
						}
					}
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf("#%d · %s", run.DatabaseID, run.Event)).FontSize(11).TextColor(tk.TextDescription)
					ui.Spacer(c)
					if run.Failed() {
						busy := m.github.fixingCI == run.DatabaseID
						lbl := locales.GhCIAutoFix()
						if busy {
							lbl = locales.GhCIAutoFixing()
						}
						if action.Button(c, lbl, action.ButtonProps{Variant: action.Primary, Size: theme.Small}).
							Label(locales.GhCIAutoFix() + " #" + strconv.FormatInt(run.DatabaseID, 10)).Disabled(busy || m.github.creating).Clicked() {
							m.startCIAutoFix(s, run)
						}
					}
				})
			})
		}
	})
}

func (m *Model) startCIAutoFix(src agent.Snapshot, run gitx.CIRun) {
	if m.github.fixingCI != 0 {
		return
	}
	if m.settings.hooks != nil && m.settings.hooks.WorkflowsRun.TriggerCIFix != nil {
		trigger := m.settings.hooks.WorkflowsRun.TriggerCIFix
		m.github.fixingCI = run.DatabaseID
		dir := projectOf(src)
		finish := func(id string, err error) {
			m.github.fixingCI = 0
			if err != nil {
				m.github.problem = err.Error()
				return
			}
			m.github.open = false
			m.toast(feedback.ToastProps{Title: locales.GhCIAutoFixStarted(id), Type: feedback.ToastSuccess})
		}
		if m.post == nil {
			rec, err := trigger(context.Background(), dir, run.HeadBranch, run.DatabaseID, src.Provider)
			finish(rec.ID, err)
			return
		}
		post := m.post
		m.background(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			rec, err := trigger(ctx, dir, run.HeadBranch, run.DatabaseID, src.Provider)
			post(func() { finish(rec.ID, err) })
		})
		return
	}

	// Fallback when headless workflow hook is unavailable (e.g. standalone view tests):
	// fetch failed CI logs and launch an isolated worktree fix session.
	m.github.fixingCI = run.DatabaseID
	finishFallback := func(logs string, err error) {
		m.github.fixingCI = 0
		if err != nil {
			m.github.problem = err.Error()
			return
		}
		req := app.NewSessionRequest{
			Provider:   src.Provider,
			Cwd:        projectOf(src),
			Permission: src.Permission,
			Worktree:   true,
		}
		id, err := m.core.NewSession(req)
		if err != nil {
			m.github.problem = createProblem(err)
			return
		}
		_ = m.core.Rename(id, fmt.Sprintf("CI Fix #%d", run.DatabaseID))
		prompt := fmt.Sprintf("Fix failing GitHub Actions CI run #%d (%s on %s).\n\nFailed logs:\n```\n%s\n```",
			run.DatabaseID, run.WorkflowName, run.HeadBranch, logs)
		_ = m.core.Send(id, prompt)
		m.github.open = false
		m.Refresh()
		m.Select(id)
		m.showSession()
		m.toast(feedback.ToastProps{Title: locales.GhCIAutoFixStarted(id), Type: feedback.ToastSuccess})
	}
	if m.post == nil {
		logs, err := m.core.FailedCILogs(src.ID, run.DatabaseID)
		finishFallback(logs, err)
		return
	}
	core, post := m.core, m.post
	m.background(func() {
		logs, err := core.FailedCILogs(src.ID, run.DatabaseID)
		post(func() { finishFallback(logs, err) })
	})
}
