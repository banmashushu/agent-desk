// Package workflow implements Agent Desk's headless, GUI-independent
// multi-agent workflow engine supporting parallel fan-out, conditional edges
// (on_success / on_failure), bounded retry loops, human gates, persistent run
// history, and git worktree isolation (both run-level and per-node).
package workflow

import (
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/session"
)

// RunStatus reports the lifecycle state of a workflow execution.
type RunStatus string

const (
	RunPending     RunStatus = "pending"
	RunRunning     RunStatus = "running"
	RunWaitingGate RunStatus = "waiting_gate"
	RunDone        RunStatus = "done"
	RunFailed      RunStatus = "failed"
	RunStopped     RunStatus = "stopped"
)

// Terminal reports whether s is a finished run state.
func (s RunStatus) Terminal() bool {
	return s == RunDone || s == RunFailed || s == RunStopped
}

// NodeStatus reports the lifecycle state of one workflow node during a run.
type NodeStatus string

const (
	NodeIdle        NodeStatus = "idle"
	NodeRunning     NodeStatus = "running"
	NodeWaitingGate NodeStatus = "waiting_gate"
	NodeDone        NodeStatus = "done"
	NodeFailed      NodeStatus = "failed"
	NodeSkipped     NodeStatus = "skipped"
)

// Terminal reports whether s is a terminal state for the current iteration.
func (s NodeStatus) Terminal() bool {
	return s == NodeDone || s == NodeFailed || s == NodeSkipped
}

// NodeState captures the live and persisted execution state of one node.
type NodeState struct {
	NodeID                string      `json:"nodeId"`
	Status                NodeStatus  `json:"status"`
	Attempts              int         `json:"attempts,omitempty"`
	SessionID             string      `json:"sessionId,omitempty"`
	WorktreeDir           string      `json:"worktreeDir,omitempty"`
	WorktreePath          string      `json:"worktreePath,omitempty"`
	WorktreeRepo          string      `json:"worktreeRepo,omitempty"`
	WorktreeRef           string      `json:"worktreeRef,omitempty"`
	WorktreeBase          string      `json:"worktreeBase,omitempty"`
	WorktreeCarriedDirty  bool        `json:"worktreeCarriedDirty,omitempty"`
	WorktreeMerged        bool        `json:"worktreeMerged,omitempty"`
	WorktreeMergeFiles    int         `json:"worktreeMergeFiles,omitempty"`
	WorktreeMergeErr      string      `json:"worktreeMergeErr,omitempty"`
	WorktreeMergeConflict string      `json:"worktreeMergeConflict,omitempty"`
	Output                string      `json:"output,omitempty"`
	ExitCode              int         `json:"exitCode,omitempty"`
	HasExit               bool        `json:"hasExit,omitempty"`
	GateNote              string      `json:"gateNote,omitempty"`
	ErrText               string      `json:"errText,omitempty"`
	Usage                 agent.Usage `json:"usage,omitempty"`
	CostUSD               float64     `json:"costUsd,omitempty"`
	StartedAt             time.Time   `json:"startedAt,omitempty"`
	FinishedAt            time.Time   `json:"finishedAt,omitempty"`
}

// Clone returns a copy of n.
func (n NodeState) Clone() *NodeState {
	c := n
	return &c
}

// PendingReplanInfo describes a mid-flight adaptive plan pivot awaiting human
// confirmation before downstream nodes are dispatched.
type PendingReplanInfo struct {
	Action      string    `json:"action"` // insert_steps | replace_remaining | pause_for_human
	Reason      string    `json:"reason"`
	FromNodeID  string    `json:"fromNodeId,omitempty"`
	NewTitles   []string  `json:"newTitles,omitempty"`
	Questions   []string  `json:"questions,omitempty"`
	RequestedAt time.Time `json:"requestedAt,omitempty"`
}

// Clone returns a deep copy of p.
func (p *PendingReplanInfo) Clone() *PendingReplanInfo {
	if p == nil {
		return nil
	}
	cp := *p
	cp.NewTitles = slices.Clone(p.NewTitles)
	cp.Questions = slices.Clone(p.Questions)
	return &cp
}

// RunRecord is a complete immutable snapshot of a workflow run, persisted to
// ~/.agent-desk/workflow-runs.json and broadcast to UI / CLI subscribers.
type RunRecord struct {
	ID                   string                `json:"id"`
	Title                string                `json:"title,omitempty"`
	WorkflowID           string                `json:"workflowId"`
	WorkflowName         string                `json:"workflowName"`
	Task                 string                `json:"task"`
	Cwd                  string                `json:"cwd"`
	WorktreeDir          string                `json:"worktreeDir,omitempty"`
	WorktreePath         string                `json:"worktreePath,omitempty"`
	WorktreeRepo         string                `json:"worktreeRepo,omitempty"`
	WorktreeRef          string                `json:"worktreeRef,omitempty"`
	WorktreeBase         string                `json:"worktreeBase,omitempty"`
	WorktreeCarriedDirty bool                  `json:"worktreeCarriedDirty,omitempty"`
	WorktreeMerged       bool                  `json:"worktreeMerged,omitempty"`
	WorktreeMergeFiles   int                   `json:"worktreeMergeFiles,omitempty"`
	PRURL                string                `json:"prUrl,omitempty"`
	Trigger              string                `json:"trigger,omitempty"` // "canvas", "cli", "cron", "github_ci_failure", "deeplink", "smart_plan"
	DossierID            string                `json:"dossierId,omitempty"`
	PendingReplan        *PendingReplanInfo    `json:"pendingReplan,omitempty"`
	// CustomGraph reports that this run was launched from a dynamically generated
	// or unsaved ad-hoc graph rather than an unmodified catalog template, so it
	// must not be flagged as outdated or overwritten by catalog lookup.
	CustomGraph bool `json:"customGraph,omitempty"`
	Status      RunStatus             `json:"status"`
	Error                string                `json:"error,omitempty"`
	StartedAt            time.Time             `json:"startedAt"`
	FinishedAt           time.Time             `json:"finishedAt,omitempty"`
	Nodes                map[string]*NodeState `json:"nodes"`
	LoopCounts           map[string]int        `json:"loopCounts,omitempty"`
	Graph                config.WorkflowGraph  `json:"graph"`
}

// Clone returns a deep copy of r safe to read outside locks.
func (r RunRecord) Clone() RunRecord {
	out := r
	out.Graph = r.Graph.Clone()
	out.PendingReplan = r.PendingReplan.Clone()
	out.Nodes = make(map[string]*NodeState, len(r.Nodes))
	for k, v := range r.Nodes {
		if v != nil {
			out.Nodes[k] = v.Clone()
		}
	}
	if len(r.LoopCounts) > 0 {
		out.LoopCounts = make(map[string]int, len(r.LoopCounts))
		for k, v := range r.LoopCounts {
			out.LoopCounts[k] = v
		}
	}
	return out
}

// TotalUsage sums recorded token usage and estimated USD cost across all nodes in r.
func (r RunRecord) TotalUsage() (agent.Usage, float64) {
	var total agent.Usage
	var cost float64
	for _, st := range r.Nodes {
		if st == nil {
			continue
		}
		total = total.Plus(st.Usage)
		cost += st.CostUSD
	}
	return total, cost
}

// DisplayTitle returns the concise human-facing requirement title for this run,
// preferring an explicit/renamed Title, then a smart summary derived from Task,
// and falling back to WorkflowName or ID.
func (r RunRecord) DisplayTitle() string {
	if t := strings.TrimSpace(r.Title); t != "" {
		return t
	}
	if t := strings.TrimSpace(session.InitialTitle(r.Task)); t != "" {
		return t
	}
	if t := strings.TrimSpace(r.WorkflowName); t != "" {
		return t
	}
	return r.ID
}

// RunRequest configures a new headless or interactive workflow execution.
type RunRequest struct {
	Graph             config.WorkflowGraph
	Title             string
	Task              string
	Cwd               string
	Worktree          bool
	Env               []string
	Trigger           string
	DossierID         string
	CustomGraph       bool
	AutoApproveGates  bool
	PermissionCeiling agent.Permission
	DisallowShell     bool
}

// RerunRequest configures an in-place rerun of an existing workflow run
// starting from a specific stage (or from failed/incomplete nodes when
// FromNodeID is empty), preserving the same RunRecord ID, completed upstream
// outputs, and isolated git worktree.
type RerunRequest struct {
	RunID             string
	FromNodeID        string
	Note              string
	Env               []string
	AutoApproveGates  bool
	PermissionCeiling agent.Permission
	DisallowShell     bool
	// Graph optionally replaces the run's snapshotted workflow graph with an
	// updated template definition during this in-place rerun. Completed upstream
	// nodes whose IDs still exist in Graph (and are not reset) preserve their
	// outputs; removed nodes are dropped and newly added nodes run fresh.
	Graph *config.WorkflowGraph
}

// RerunPlan previews which nodes will be preserved, which will be reset and
// re-run, which incomplete upstream prerequisites or active sibling branches
// must also be reset, and which loop-body/loop-exit nodes are triggered by
// loop back-edges during an in-place rerun.
type RerunPlan struct {
	FromNodeID      string
	ResetIDs        map[string]bool
	PrereqIDs       map[string]bool
	InterruptedIDs  map[string]bool
	AddedIDs        map[string]bool
	RemovedTitles   []string
	LoopPendingIDs  map[string]bool
	LoopExitIDs     map[string]bool
	PreservedIDs    map[string]bool
	InterruptActive bool
}

func cloneStrings(in []string) []string {
	return slices.Clone(in)
}
