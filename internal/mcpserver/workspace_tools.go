package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MemoryHit is a project memory record returned by memory_search / memory_save.
type MemoryHit struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Title    string `json:"title"`
	Content  string `json:"content"`
	Source   string `json:"source,omitempty"`
}

// WorkflowRunInfo summarizes a headless workflow execution for MCP callers.
type WorkflowRunInfo struct {
	RunID        string            `json:"run_id"`
	WorkflowID   string            `json:"workflow_id"`
	WorkflowName string            `json:"workflow_name"`
	Status       string            `json:"status"`
	WorktreeDir  string            `json:"worktree_dir,omitempty"`
	WorktreeRef  string            `json:"worktree_ref,omitempty"`
	Error        string            `json:"error,omitempty"`
	NodeStatuses map[string]string `json:"node_statuses,omitempty"`
}

// CIRunSummary describes a GitHub Actions workflow run for MCP callers.
type CIRunSummary struct {
	RunID        int64  `json:"run_id"`
	WorkflowName string `json:"workflow_name"`
	Branch       string `json:"branch"`
	ShortSHA     string `json:"short_sha"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	URL          string `json:"url,omitempty"`
}

// WorkspaceControlPlane provides Agent Desk's workspace-level MCP capabilities:
// shared project memory, multi-agent blackboard KV, child worktree diffs,
// headless workflow launching, and GitHub CI run/log inspection.
type WorkspaceControlPlane interface {
	SearchMemory(sessionID, query string) ([]MemoryHit, error)
	SaveMemory(sessionID, category, title, content string) (MemoryHit, error)
	KVGet(sessionID, key string) (string, bool, error)
	KVSet(sessionID, key, value string) error
	KVList(sessionID string) (map[string]string, error)
	AgentDiff(callerID, agentID string) (string, error)
	RunWorkflow(ctx context.Context, callerID, workflowID, task string, worktree bool) (WorkflowRunInfo, error)
	RerunWorkflow(ctx context.Context, callerID, runID, fromNodeID, note string) (WorkflowRunInfo, error)
	WorkflowStatus(runID string) (WorkflowRunInfo, error)
	CancelWorkflow(callerID, runID string) (WorkflowRunInfo, error)
	ListCIRuns(ctx context.Context, sessionID, branch string, limit int) ([]CIRunSummary, error)
	FailedCILogs(ctx context.Context, sessionID string, runID int64) (string, error)
}

type memorySearchInput struct {
	Query string `json:"query,omitempty" jsonschema:"optional keyword to filter project memories; empty returns all memories for this project"`
}

type memorySaveInput struct {
	Category string `json:"category,omitempty" jsonschema:"pitfall, architecture, build, or convention"`
	Title    string `json:"title" jsonschema:"short title for the project rule or takeaway"`
	Content  string `json:"content" jsonschema:"clear, actionable rule or lesson shared across all agents in this project"`
}

type kvGetInput struct {
	Key string `json:"key" jsonschema:"blackboard key name"`
}

type kvSetInput struct {
	Key   string `json:"key" jsonschema:"blackboard key name"`
	Value string `json:"value" jsonschema:"value to store (plain text or JSON) for sibling and parent/child agents"`
}

type kvListInput struct{}

type agentDiffInput struct {
	AgentID string `json:"agent_id" jsonschema:"child agent session ID whose git diff to inspect"`
}

type runWorkflowInput struct {
	WorkflowID string `json:"workflow_id" jsonschema:"workflow ID or name (e.g. dev-loop, ci-autofix, roundtable, or a custom workflow ID)"`
	Task       string `json:"task" jsonschema:"task prompt or input for the workflow"`
	Worktree   bool   `json:"worktree,omitempty" jsonschema:"run the workflow in a dedicated isolated git worktree"`
}

type workflowStatusInput struct {
	RunID string `json:"run_id" jsonschema:"workflow run ID returned by run_workflow"`
}

type rerunWorkflowInput struct {
	RunID      string `json:"run_id" jsonschema:"existing workflow run ID to rerun in-place (keeps the same run_id and git worktree)"`
	FromNodeID string `json:"from_node_id,omitempty" jsonschema:"optional stage/node ID to start re-running from (preserves completed upstream stages; omit to retry failed/incomplete stages)"`
	Note       string `json:"note,omitempty" jsonschema:"optional extra guidance injected into an agent starting stage prompt (or surfaced as review context on a human gate stage; ignored for shell/input stages)"`
}

type ciRunsInput struct {
	Branch string `json:"branch,omitempty" jsonschema:"optional git branch filter"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum runs to return (default 10)"`
}

type ciLogsInput struct {
	RunID int64 `json:"run_id" jsonschema:"GitHub Actions run ID from github_ci_runs"`
}

func (s *Server) addWorkspaceTools(srv *mcp.Server, sessionID string, policy SessionPolicy) {
	ws := s.opts.Workspace
	if ws == nil {
		return
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_search",
		Description: "Search Agent Desk's shared project memory (pitfalls, architecture decisions, build/test commands, and conventions shared across all engines).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in memorySearchInput) (*mcp.CallToolResult, map[string]any, error) {
		if err := s.live(sessionID); err != nil {
			return nil, nil, err
		}
		hits, err := ws.SearchMemory(sessionID, in.Query)
		if err != nil {
			return nil, nil, err
		}
		if len(hits) == 0 {
			return textResult("No matching project memories found."), map[string]any{"memories": []MemoryHit{}}, nil
		}
		var b strings.Builder
		for _, h := range hits {
			fmt.Fprintf(&b, "- [%s] %s: %s\n", h.Category, h.Title, h.Content)
		}
		return textResult(strings.TrimSpace(b.String())), map[string]any{"memories": hits}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_save",
		Description: "Save a durable project lesson, pitfall, build command, or architecture convention to Agent Desk's shared project memory so all engines remember it.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in memorySaveInput) (*mcp.CallToolResult, MemoryHit, error) {
		if err := s.live(sessionID); err != nil {
			return nil, MemoryHit{}, err
		}
		if policy.PlanMode {
			return nil, MemoryHit{}, errors.New("memory_save is disabled while Plan mode is active")
		}
		hit, err := ws.SaveMemory(sessionID, in.Category, in.Title, in.Content)
		if err != nil {
			return nil, MemoryHit{}, err
		}
		return textResult(fmt.Sprintf("Saved project memory %q (%s).", hit.Title, hit.ID)), hit, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "shared_kv_get",
		Description: "Read a value from the session tree's shared multi-agent blackboard (ideal for passing structured state, schemas, or long artifacts between parent and child agents without truncation).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in kvGetInput) (*mcp.CallToolResult, map[string]any, error) {
		if err := s.live(sessionID); err != nil {
			return nil, nil, err
		}
		val, found, err := ws.KVGet(sessionID, in.Key)
		if err != nil {
			return nil, nil, err
		}
		if !found {
			return textResult(fmt.Sprintf("Key %q is not set.", in.Key)), map[string]any{"found": false, "value": ""}, nil
		}
		return textResult(val), map[string]any{"found": true, "value": val}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "shared_kv_set",
		Description: "Write a key-value entry to the session tree's shared multi-agent blackboard so parent and sibling agents can read it via shared_kv_get.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in kvSetInput) (*mcp.CallToolResult, map[string]any, error) {
		if err := s.live(sessionID); err != nil {
			return nil, nil, err
		}
		if policy.PlanMode {
			return nil, nil, errors.New("shared_kv_set is disabled while Plan mode is active")
		}
		if err := ws.KVSet(sessionID, in.Key, in.Value); err != nil {
			return nil, nil, err
		}
		return textResult(fmt.Sprintf("Stored blackboard key %q (%d bytes).", in.Key, len(in.Value))), map[string]any{"ok": true}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "shared_kv_list",
		Description: "List all keys currently stored on the session tree's shared multi-agent blackboard.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ kvListInput) (*mcp.CallToolResult, map[string]any, error) {
		if err := s.live(sessionID); err != nil {
			return nil, nil, err
		}
		items, err := ws.KVList(sessionID)
		if err != nil {
			return nil, nil, err
		}
		keys := make([]string, 0, len(items))
		for k := range items {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) == 0 {
			return textResult("Shared blackboard is empty."), map[string]any{"keys": []string{}}, nil
		}
		return textResult("Blackboard keys: " + strings.Join(keys, ", ")), map[string]any{"keys": keys, "values": items}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_agent_diff",
		Description: "Inspect what a child agent session changed in its working directory or worktree since its base: committed, staged and unstaged edits and new untracked files (ignored files excluded), as a file list with line counts and the patch.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in agentDiffInput) (*mcp.CallToolResult, map[string]any, error) {
		if err := s.live(sessionID); err != nil {
			return nil, nil, err
		}
		diff, err := ws.AgentDiff(sessionID, in.AgentID)
		if err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(diff) == "" {
			return textResult("No uncommitted or branch changes in that agent's workspace."), map[string]any{"diff": ""}, nil
		}
		return textResult(diff), map[string]any{"diff": diff}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "run_workflow",
		Description: "Launch an Agent Desk headless multi-agent workflow (with conditional branches, bounded retry loops, human approval gates, and optional git worktree isolation) in the background. Human gate nodes always pause for user approval in the Agent Desk UI.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in runWorkflowInput) (*mcp.CallToolResult, WorkflowRunInfo, error) {
		if err := s.live(sessionID); err != nil {
			return nil, WorkflowRunInfo{}, err
		}
		if policy.PlanMode {
			return nil, WorkflowRunInfo{}, errors.New("run_workflow is disabled while Plan mode is active")
		}
		info, err := ws.RunWorkflow(ctx, sessionID, in.WorkflowID, in.Task, in.Worktree)
		if err != nil {
			return nil, WorkflowRunInfo{}, err
		}
		return textResult(fmt.Sprintf("Started workflow %s (%s) with status %s.", info.WorkflowName, info.RunID, info.Status)), info, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "rerun_workflow",
		Description: "Rerun an existing workflow run in-place (preserving the same run_id, completed upstream stages, and git worktree) starting from a specific stage node_id (or from failed/incomplete nodes when from_node_id is omitted). Incomplete upstream prerequisites are automatically included. Human gate nodes still pause for user approval in the Agent Desk UI.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in rerunWorkflowInput) (*mcp.CallToolResult, WorkflowRunInfo, error) {
		if err := s.live(sessionID); err != nil {
			return nil, WorkflowRunInfo{}, err
		}
		if policy.PlanMode {
			return nil, WorkflowRunInfo{}, errors.New("rerun_workflow is disabled while Plan mode is active")
		}
		info, err := ws.RerunWorkflow(ctx, sessionID, in.RunID, in.FromNodeID, in.Note)
		if err != nil {
			return nil, WorkflowRunInfo{}, err
		}
		if from := strings.TrimSpace(in.FromNodeID); from != "" {
			return textResult(fmt.Sprintf("Rerunning workflow %s (%s) from node %q; status is now %s.", info.WorkflowName, info.RunID, from, info.Status)), info, nil
		}
		return textResult(fmt.Sprintf("Retrying workflow %s (%s) in-place; status is now %s.", info.WorkflowName, info.RunID, info.Status)), info, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_workflow_status",
		Description: "Check the live status and per-node progress of a workflow run started via run_workflow.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in workflowStatusInput) (*mcp.CallToolResult, WorkflowRunInfo, error) {
		if err := s.live(sessionID); err != nil {
			return nil, WorkflowRunInfo{}, err
		}
		var (
			info WorkflowRunInfo
			err  error
		)
		if scoped, ok := ws.(interface {
			WorkflowStatusForCaller(callerID, runID string) (WorkflowRunInfo, error)
		}); ok {
			info, err = scoped.WorkflowStatusForCaller(sessionID, in.RunID)
		} else {
			info, err = ws.WorkflowStatus(in.RunID)
		}
		if err != nil {
			return nil, WorkflowRunInfo{}, err
		}
		raw, _ := json.MarshalIndent(info, "", "  ")
		return textResult(string(raw)), info, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "cancel_workflow",
		Description: "Stop a running or waiting workflow run that was launched via run_workflow in this session tree.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in workflowStatusInput) (*mcp.CallToolResult, WorkflowRunInfo, error) {
		if err := s.live(sessionID); err != nil {
			return nil, WorkflowRunInfo{}, err
		}
		info, err := ws.CancelWorkflow(sessionID, in.RunID)
		if err != nil {
			return nil, WorkflowRunInfo{}, err
		}
		return textResult(fmt.Sprintf("Cancelled workflow %s (%s); status is now %s.", info.WorkflowName, info.RunID, info.Status)), info, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "github_ci_runs",
		Description: "List recent GitHub Actions CI runs for this repository (status, conclusion, branch, commit SHA, and run ID).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ciRunsInput) (*mcp.CallToolResult, map[string]any, error) {
		if err := s.live(sessionID); err != nil {
			return nil, nil, err
		}
		runs, err := ws.ListCIRuns(ctx, sessionID, in.Branch, in.Limit)
		if err != nil {
			return nil, nil, err
		}
		if len(runs) == 0 {
			return textResult("No GitHub Actions runs found."), map[string]any{"runs": []CIRunSummary{}}, nil
		}
		var b strings.Builder
		for _, r := range runs {
			fmt.Fprintf(&b, "- #%d [%s/%s] %s (%s @ %s)\n", r.RunID, r.Status, r.Conclusion, r.WorkflowName, r.Branch, r.ShortSHA)
		}
		return textResult(strings.TrimSpace(b.String())), map[string]any{"runs": runs}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "github_ci_logs",
		Description: "Fetch trimmed failed step logs for a failing GitHub Actions CI run ID so you can diagnose and fix CI failures.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ciLogsInput) (*mcp.CallToolResult, map[string]any, error) {
		if err := s.live(sessionID); err != nil {
			return nil, nil, err
		}
		logs, err := ws.FailedCILogs(ctx, sessionID, in.RunID)
		if err != nil {
			return nil, nil, err
		}
		return textResult(logs), map[string]any{"run_id": in.RunID, "logs": logs}, nil
	})
}
