package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/internal/workflow"
)

// CIFixRequest configures a headless GitHub Actions CI failure auto-fix run.
type CIFixRequest struct {
	Dir           string
	Branch        string
	RunID         int64
	Provider      agent.Provider
	VerifyCommand string
	MaxIterations int
	Worktree      bool
	Trigger       string
}

// DetectVerifyCommand inspects dir for standard project build/test manifests
// and returns a sensible default local verification command.
func DetectVerifyCommand(dir string) string {
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	switch {
	case exists("go.mod"):
		return "go test ./..."
	case exists("Cargo.toml"):
		return "cargo test"
	case exists("package.json"):
		return "npm test"
	case exists("pyproject.toml"), exists("pytest.ini"):
		return "pytest"
	case exists("Makefile"):
		return "make test"
	default:
		return ""
	}
}

// BuildCIAutoFixGraph constructs a worktree-isolated bounded retry workflow
// graph tailored to fixing a failing GitHub Actions CI run.
func BuildCIAutoFixGraph(provider agent.Provider, verifyCmd string, maxLoops int) config.WorkflowGraph {
	if !provider.Valid() {
		provider = agent.Claude
	}
	if maxLoops <= 0 {
		maxLoops = config.DefaultLoopMaxIterations
	}
	if maxLoops > config.MaxLoopIterations {
		maxLoops = config.MaxLoopIterations
	}
	g := config.WorkflowGraph{
		ID:          "builtin:ci-autofix",
		Name:        "GitHub CI Auto-Fix",
		Description: "Analyze GitHub Actions failure logs, apply a focused fix in an isolated worktree, and verify locally with bounded retries.",
		Worktree:    true,
		BuiltIn:     true,
		Nodes: []config.WorkflowNode{
			{ID: "start", Kind: config.NodeInput, Title: "CI Failure Context"},
			{
				ID:         "fix",
				Kind:       config.NodeAgent,
				Title:      agent.ProviderDisplayName(provider) + " Fix CI",
				Provider:   string(provider),
				Permission: string(agent.PermissionEdit),
				Prompt: "Analyze the GitHub Actions CI failure below (attempt {{iteration}}), locate the root cause in this repository, and apply a clean, minimal fix.\n\n" +
					"{{task}}\n\n" +
					"Previous verification feedback (if any):\n{{upstream}}",
			},
		},
		Edges: []config.WorkflowEdge{
			{ID: "c1", From: "start", To: "fix"},
		},
	}

	if strings.TrimSpace(verifyCmd) != "" {
		g.Nodes = append(g.Nodes,
			config.WorkflowNode{
				ID:      "verify",
				Kind:    config.NodeShell,
				Title:   "Local Verify",
				Command: strings.TrimSpace(verifyCmd),
			},
			config.WorkflowNode{
				ID:         "summary",
				Kind:       config.NodeAgent,
				Title:      "Fix Summary",
				Provider:   string(provider),
				Permission: string(agent.PermissionPlan),
				Prompt: "Local verification passed (do not modify files). Summarize the CI root cause, changed files, and verification result concisely for a commit/PR.\n\n" +
					"{{task}}\n\n{{upstream}}",
			},
		)
		g.Edges = append(g.Edges,
			config.WorkflowEdge{ID: "c2", From: "fix", To: "verify"},
			config.WorkflowEdge{ID: "c3", From: "verify", To: "fix", Condition: config.EdgeOnFailure, Loop: true, MaxIterations: maxLoops},
			config.WorkflowEdge{ID: "c4", From: "verify", To: "summary", Condition: config.EdgeOnSuccess},
		)
	}
	config.AutoLayoutWorkflow(&g)
	return g
}

// FormatCIFixTask builds a structured, prompt-ready summary of a failing CI run
// and its trimmed failed step logs.
func FormatCIFixTask(run gitx.CIRun, logs string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "GitHub Actions CI Failure\n")
	if run.WorkflowName != "" {
		fmt.Fprintf(&b, "- Workflow: %s\n", run.WorkflowName)
	}
	if run.Name != "" && run.Name != run.WorkflowName {
		fmt.Fprintf(&b, "- Run: %s\n", run.Name)
	}
	fmt.Fprintf(&b, "- Run ID: %d\n", run.DatabaseID)
	if run.HeadBranch != "" {
		fmt.Fprintf(&b, "- Branch: %s (%s)\n", run.HeadBranch, run.ShortSHA())
	}
	if run.URL != "" {
		fmt.Fprintf(&b, "- URL: %s\n", run.URL)
	}
	if strings.TrimSpace(logs) != "" {
		b.WriteString("\n### Failed CI Logs\n```\n")
		b.WriteString(strings.TrimSpace(logs))
		b.WriteString("\n```\n")
	}
	return b.String()
}

// triggerCIFix fetches the failed GitHub Actions CI run & logs and launches the
// bounded CI Auto-Fix workflow inside an isolated git worktree.
func (e *engine) triggerCIFix(ctx context.Context, req CIFixRequest) (workflow.RunRecord, gitx.CIRun, error) {
	if e.worktrees == nil {
		return workflow.RunRecord{}, gitx.CIRun{}, errors.New("git/gh is unavailable")
	}
	if e.workflows == nil {
		return workflow.RunRecord{}, gitx.CIRun{}, errors.New("workflow engine unavailable")
	}
	dir := strings.TrimSpace(req.Dir)
	if dir == "" {
		return workflow.RunRecord{}, gitx.CIRun{}, errors.New("repository directory is required")
	}

	var target gitx.CIRun
	if req.RunID > 0 {
		target = gitx.CIRun{DatabaseID: req.RunID, HeadBranch: req.Branch}
		if runs, err := e.worktrees.ListCIRuns(ctx, dir, req.Branch, 20); err == nil {
			for _, r := range runs {
				if r.DatabaseID == req.RunID {
					target = r
					break
				}
			}
		}
	} else {
		runs, err := e.worktrees.ListCIRuns(ctx, dir, req.Branch, 20)
		if err != nil {
			return workflow.RunRecord{}, gitx.CIRun{}, err
		}
		for _, r := range runs {
			if r.Failed() {
				target = r
				break
			}
		}
		if target.DatabaseID == 0 {
			return workflow.RunRecord{}, gitx.CIRun{}, errors.New("no failed GitHub Actions CI run found")
		}
	}

	logs, err := e.worktrees.FailedCILogs(ctx, dir, target.DatabaseID)
	if err != nil {
		return workflow.RunRecord{}, target, fmt.Errorf("fetch failed CI logs for run %d: %w", target.DatabaseID, err)
	}

	prov := req.Provider
	if !prov.Valid() {
		if ps := e.sessions.Providers(); len(ps) > 0 {
			prov = ps[0]
		} else {
			prov = agent.Claude
		}
	}
	verifyCmd := strings.TrimSpace(req.VerifyCommand)
	if verifyCmd == "" {
		verifyCmd = DetectVerifyCommand(dir)
	}
	graph := BuildCIAutoFixGraph(prov, verifyCmd, req.MaxIterations)
	task := FormatCIFixTask(target, logs)

	trigger := req.Trigger
	if trigger == "" {
		trigger = "github_ci_failure"
	}
	rec, err := e.workflows.Start(ctx, workflow.RunRequest{
		Graph:            graph,
		Task:             task,
		Cwd:              dir,
		Worktree:         req.Worktree || graph.Worktree,
		Trigger:          trigger,
		CustomGraph:      true,
		AutoApproveGates: true,
	})
	return rec, target, err
}
