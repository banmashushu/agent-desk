package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// AutomationRunInfo summarizes one recorded execution of an automation.
type AutomationRunInfo struct {
	ID         string `json:"id"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
	Trigger    string `json:"trigger,omitempty"`
	Status     string `json:"status"`
	SessionID  string `json:"session_id,omitempty"`
	WorkflowID string `json:"workflow_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Error      string `json:"error,omitempty"`
}

// AutomationInfo describes a saved Agent Desk scheduled automation for MCP callers.
type AutomationInfo struct {
	ID                  string              `json:"id"`
	Name                string              `json:"name"`
	Trigger             string              `json:"trigger"`
	Schedule            string              `json:"schedule,omitempty"`
	NextRunAt           string              `json:"next_run_at,omitempty"`
	WorkflowID          string              `json:"workflow_id,omitempty"`
	Branch              string              `json:"branch,omitempty"`
	VerifyCommand       string              `json:"verify_command,omitempty"`
	Provider            string              `json:"provider"`
	Permission          string              `json:"permission"`
	Cwd                 string              `json:"cwd"`
	Prompt              string              `json:"prompt,omitempty"`
	Worktree            bool                `json:"worktree"`
	ReuseSession        bool                `json:"reuse_session"`
	Enabled             bool                `json:"enabled"`
	LastRunAt           string              `json:"last_run_at,omitempty"`
	LastSessionID       string              `json:"last_session_id,omitempty"`
	LastError           string              `json:"last_error,omitempty"`
	ConsecutiveFailures int                 `json:"consecutive_failures,omitempty"`
	PausedReason        string              `json:"paused_reason,omitempty"`
	ExternalSource      string              `json:"external_source,omitempty"`
	ExternalID          string              `json:"external_id,omitempty"`
	HistoryCount        int                 `json:"history_count"`
	History             []AutomationRunInfo `json:"history,omitempty"`
}

// ExternalAutomationInfo describes a native scheduled task discovered from
// Codex (~/.codex/automations) or Claude (~/.claude/scheduled-tasks).
type ExternalAutomationInfo struct {
	Source      string              `json:"source"`
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Schedule    string              `json:"schedule,omitempty"`
	RawSchedule string              `json:"raw_schedule,omitempty"`
	Provider    string              `json:"provider"`
	Cwd         string              `json:"cwd,omitempty"`
	Enabled     bool                `json:"enabled"`
	Status      string              `json:"status,omitempty"`
	LastRunAt   string              `json:"last_run_at,omitempty"`
	ThreadID    string              `json:"thread_id,omitempty"`
	SourcePath  string              `json:"source_path,omitempty"`
	RunCount    int                 `json:"run_count"`
	Runs        []AutomationRunInfo `json:"runs,omitempty"`
}

// AutomationListOutput is returned by list_automations.
type AutomationListOutput struct {
	FilePath    string                   `json:"file_path,omitempty"`
	Automations []AutomationInfo         `json:"automations"`
	External    []ExternalAutomationInfo `json:"external,omitempty"`
}

// UpsertAutomationRequest creates or updates a single Agent Desk automation.
type UpsertAutomationRequest struct {
	ID            string `json:"id,omitempty" jsonschema:"optional existing automation ID to update in-place (preserves run history and last session); omit to create a new automation"`
	Name          string `json:"name" jsonschema:"short display name for the scheduled task"`
	Trigger       string `json:"trigger,omitempty" jsonschema:"cron (default) or github_ci_failure"`
	Schedule      string `json:"schedule,omitempty" jsonschema:"standard 5-field cron expression (e.g. '0 9 * * 1-5' or '*/30 * * * *'); required when trigger is cron"`
	WorkflowID    string `json:"workflow_id,omitempty" jsonschema:"optional workflow ID to run instead of a single prompt (e.g. dev-loop, ci-autofix, or a custom workflow ID)"`
	Branch        string `json:"branch,omitempty" jsonschema:"optional git branch filter when trigger is github_ci_failure"`
	VerifyCommand string `json:"verify_command,omitempty" jsonschema:"optional verification shell command when trigger is github_ci_failure"`
	Provider      string `json:"provider,omitempty" jsonschema:"agent provider slug (claude, codex, antigravity, or custom); defaults to caller session provider"`
	Permission    string `json:"permission,omitempty" jsonschema:"auto (default for unattended runs), edit, plan, or ask"`
	Cwd           string `json:"cwd,omitempty" jsonschema:"workspace directory path; defaults to the caller session's project directory"`
	Prompt        string `json:"prompt,omitempty" jsonschema:"instructions sent to the agent each run; required for cron prompt automations when workflow_id is omitted"`
	Worktree      bool   `json:"worktree,omitempty" jsonschema:"run in a dedicated isolated git worktree"`
	ReuseSession  bool   `json:"reuse_session,omitempty" jsonschema:"reuse the same dedicated session across runs instead of creating a new session every time"`
	Enabled       *bool  `json:"enabled,omitempty" jsonschema:"whether the automation is enabled (defaults to true on creation)"`
}

// ImportAutomationsRequest batch-imports automations from structured entries,
// raw JSON text, or an external JSON file on disk.
type ImportAutomationsRequest struct {
	Automations []UpsertAutomationRequest `json:"automations,omitempty" jsonschema:"inline list of automation objects to import"`
	JSONText    string                    `json:"json_text,omitempty" jsonschema:"raw JSON string (array, single object, or {\"automations\": [...]}) to import"`
	FilePath    string                    `json:"file_path,omitempty" jsonschema:"workspace-relative or in-workspace path to a regular .json file containing automation definitions"`
	Overwrite   bool                      `json:"overwrite,omitempty" jsonschema:"when true, update matching existing automations in-place (preserving run history) instead of skipping duplicates"`
}

// ImportAutomationsOutput reports how many automations were added, updated, or skipped.
type ImportAutomationsOutput struct {
	Added       int              `json:"added"`
	Updated     int              `json:"updated"`
	Skipped     int              `json:"skipped"`
	FilePath    string           `json:"file_path,omitempty"`
	Automations []AutomationInfo `json:"automations"`
}

// RunAutomationOutput reports the session or workflow run started by run_automation.
type RunAutomationOutput struct {
	AutomationID string `json:"automation_id"`
	Name         string `json:"name"`
	TargetID     string `json:"target_id"`
	IsWorkflow   bool   `json:"is_workflow"`
}

// AutomationControlPlane extends WorkspaceControlPlane with scheduled automation
// management so external agents and scripts can inspect, create, import, toggle,
// trigger, and delete Agent Desk automations directly via MCP.
type AutomationControlPlane interface {
	ListAutomations(callerID, cwdFilter string, includeHistory, includeExternal bool) (AutomationListOutput, error)
	UpsertAutomation(callerID string, req UpsertAutomationRequest) (AutomationInfo, error)
	ImportAutomations(callerID string, req ImportAutomationsRequest) (ImportAutomationsOutput, error)
	ToggleAutomation(callerID, id string, enabled bool) (AutomationInfo, error)
	DeleteAutomation(callerID, id string) error
	RunAutomation(ctx context.Context, callerID, id string) (RunAutomationOutput, error)
}

type listAutomationsInput struct {
	Cwd             string `json:"cwd,omitempty" jsonschema:"optional workspace directory filter (scoped to caller's workspace)"`
	IncludeHistory  bool   `json:"include_history,omitempty" jsonschema:"when true, include recent execution history records for each automation"`
	IncludeExternal bool   `json:"include_external,omitempty" jsonschema:"when true, also discover native scheduled tasks and execution logs from Codex (~/.codex/automations) and Claude (~/.claude/scheduled-tasks)"`
}

type toggleAutomationInput struct {
	ID      string `json:"id" jsonschema:"automation ID from list_automations"`
	Enabled bool   `json:"enabled" jsonschema:"true to enable (and clear circuit-breaker pause), false to disable"`
}

type automationIDInput struct {
	ID string `json:"id" jsonschema:"automation ID from list_automations"`
}

func (s *Server) addAutomationTools(srv *mcp.Server, sessionID string, policy SessionPolicy, ap AutomationControlPlane) {
	if ap == nil {
		return
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_automations",
		Description: "List Agent Desk's saved scheduled automations (hot-reloaded from automations.json) and optionally discover external native scheduled tasks and run histories from Codex and Claude (include_external=true).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in listAutomationsInput) (*mcp.CallToolResult, AutomationListOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, AutomationListOutput{}, err
		}
		out, err := ap.ListAutomations(sessionID, in.Cwd, in.IncludeHistory, in.IncludeExternal)
		if err != nil {
			return nil, AutomationListOutput{}, err
		}
		if len(out.Automations) == 0 && len(out.External) == 0 {
			msg := "No scheduled automations configured."
			if out.FilePath != "" {
				msg += " File: " + out.FilePath
			}
			return textResult(msg), out, nil
		}
		raw, _ := json.MarshalIndent(out, "", "  ")
		return textResult(string(raw)), out, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "upsert_automation",
		Description: "Create or update an Agent Desk scheduled automation (defaults to permission='auto' for unattended execution, enabled=true, and caller's cwd/provider when omitted). Updating by ID preserves run history and reused session.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in UpsertAutomationRequest) (*mcp.CallToolResult, AutomationInfo, error) {
		if err := s.live(sessionID); err != nil {
			return nil, AutomationInfo{}, err
		}
		if policy.PlanMode {
			return nil, AutomationInfo{}, errors.New("upsert_automation is disabled while Plan mode is active")
		}
		info, err := ap.UpsertAutomation(sessionID, in)
		if err != nil {
			return nil, AutomationInfo{}, err
		}
		return textResult(fmt.Sprintf("Saved automation %q (%s), schedule=%q, permission=%s, enabled=%v.", info.Name, info.ID, info.Schedule, info.Permission, info.Enabled)), info, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "import_automations",
		Description: "Batch-import one or more external scheduled automations into Agent Desk from inline objects, a raw JSON string, or a JSON file on disk (supports array, single object, or {\"automations\": [...]}; skips duplicates unless overwrite=true).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in ImportAutomationsRequest) (*mcp.CallToolResult, ImportAutomationsOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, ImportAutomationsOutput{}, err
		}
		if policy.PlanMode {
			return nil, ImportAutomationsOutput{}, errors.New("import_automations is disabled while Plan mode is active")
		}
		out, err := ap.ImportAutomations(sessionID, in)
		if err != nil {
			return nil, ImportAutomationsOutput{}, err
		}
		return textResult(fmt.Sprintf("Imported automations: %d added, %d updated, %d skipped.", out.Added, out.Updated, out.Skipped)), out, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "toggle_automation",
		Description: "Enable or disable an Agent Desk scheduled automation by ID (re-enabling also resets circuit-breaker pause state).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in toggleAutomationInput) (*mcp.CallToolResult, AutomationInfo, error) {
		if err := s.live(sessionID); err != nil {
			return nil, AutomationInfo{}, err
		}
		if policy.PlanMode {
			return nil, AutomationInfo{}, errors.New("toggle_automation is disabled while Plan mode is active")
		}
		info, err := ap.ToggleAutomation(sessionID, in.ID, in.Enabled)
		if err != nil {
			return nil, AutomationInfo{}, err
		}
		state := "disabled"
		if info.Enabled {
			state = "enabled"
		}
		return textResult(fmt.Sprintf("Automation %q (%s) is now %s.", info.Name, info.ID, state)), info, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_automation",
		Description: "Delete an Agent Desk scheduled automation by ID.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in automationIDInput) (*mcp.CallToolResult, map[string]any, error) {
		if err := s.live(sessionID); err != nil {
			return nil, nil, err
		}
		if policy.PlanMode {
			return nil, nil, errors.New("delete_automation is disabled while Plan mode is active")
		}
		if err := ap.DeleteAutomation(sessionID, in.ID); err != nil {
			return nil, nil, err
		}
		return textResult(fmt.Sprintf("Deleted automation %s.", strings.TrimSpace(in.ID))), map[string]any{"deleted": true, "id": strings.TrimSpace(in.ID)}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "run_automation",
		Description: "Immediately trigger an Agent Desk scheduled automation by ID and return the spawned session or workflow run ID.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in automationIDInput) (*mcp.CallToolResult, RunAutomationOutput, error) {
		if err := s.live(sessionID); err != nil {
			return nil, RunAutomationOutput{}, err
		}
		if policy.PlanMode {
			return nil, RunAutomationOutput{}, errors.New("run_automation is disabled while Plan mode is active")
		}
		out, err := ap.RunAutomation(ctx, sessionID, in.ID)
		if err != nil {
			return nil, RunAutomationOutput{}, err
		}
		kind := "session"
		if out.IsWorkflow {
			kind = "workflow run"
		}
		return textResult(fmt.Sprintf("Triggered automation %q (%s) -> %s %s.", out.Name, out.AutomationID, kind, out.TargetID)), out, nil
	})
}
