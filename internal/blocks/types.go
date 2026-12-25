// Package blocks defines Agent Desk's composable CapabilityBlocks,
// deterministic PolicyEngine guardrails, AI dynamic ExecutionPlan planner,
// and compiler from ExecutionPlan to workflow.Engine's CustomGraph runtime.
package blocks

import (
	"slices"

	"agent-desk/internal/agent"
	"agent-desk/internal/dossier"
)

// BlockCategory classifies a capability block's high-level role.
type BlockCategory string

const (
	CategoryGather    BlockCategory = "gather"
	CategoryAnalyze   BlockCategory = "analyze"
	CategoryImplement BlockCategory = "implement"
	CategoryVerify    BlockCategory = "verify"
	CategoryGate      BlockCategory = "gate"
	CategoryDeliver   BlockCategory = "deliver"
)

// SideEffectLevel classifies the mutation scope of a capability block so
// PolicyEngine can enforce isolation, testing, and human approval invariants.
type SideEffectLevel string

const (
	SideEffectReadOnly      SideEffectLevel = "read_only"
	SideEffectLocalWrite    SideEffectLevel = "local_write"
	SideEffectExternalWrite SideEffectLevel = "external_write"
)

// IsolationMode controls git worktree isolation for a block.
type IsolationMode string

const (
	IsolationNone              IsolationMode = "none"
	IsolationSharedWorktree    IsolationMode = "shared_worktree"
	IsolationEphemeralWorktree IsolationMode = "ephemeral_worktree"
)

// ExecutorKind specifies how a capability block executes.
type ExecutorKind string

const (
	ExecutorAgent     ExecutorKind = "agent"
	ExecutorShell     ExecutorKind = "shell"
	ExecutorMCPAction ExecutorKind = "mcp_action"
	ExecutorHumanGate ExecutorKind = "human_gate"
)

// BlockExecutor binds a block to an AI agent/profile (+ mounted Skills),
// deterministic shell command, MCP connector action, or human approval gate.
type BlockExecutor struct {
	Kind           ExecutorKind   `json:"kind"`
	ProfileID      string         `json:"profileId,omitempty"`
	Provider       agent.Provider `json:"provider,omitempty"`
	Model          string         `json:"model,omitempty"`
	Effort         string         `json:"effort,omitempty"`
	Skills         []string       `json:"skills,omitempty"`
	SystemGuidance string         `json:"systemGuidance,omitempty"`
	Command        string         `json:"command,omitempty"`
	TimeoutSec     int            `json:"timeoutSec,omitempty"`
	Connector      string         `json:"connector,omitempty"`
	ToolName       string         `json:"toolName,omitempty"`
}

// BlockBoundary declares the permission ceiling, side-effect class, isolation,
// and approval requirement of a capability block.
type BlockBoundary struct {
	PermissionCeiling     agent.Permission `json:"permissionCeiling"`
	SideEffect            SideEffectLevel  `json:"sideEffect"`
	Isolation             IsolationMode    `json:"isolation"`
	RequiresHumanApproval bool             `json:"requiresHumanApproval,omitempty"`
	AllowNetwork          bool             `json:"allowNetwork,omitempty"`
}

// CapabilityBlock is a reusable, boundary-enforced orchestration unit composed
// dynamically by the Planner around a shared TaskDossier.
type CapabilityBlock struct {
	ID          string                     `json:"id"`
	Name        string                     `json:"name"`
	Category    BlockCategory              `json:"category"`
	Description string                     `json:"description"`
	WhenToUse   string                     `json:"whenToUse"`
	Builtin     bool                       `json:"builtin,omitempty"`
	Executor    BlockExecutor              `json:"executor"`
	Boundary    BlockBoundary              `json:"boundary"`
	Contract    dossier.ProjectionContract `json:"contract"`
}

// Clone returns a deep copy of b.
func (b CapabilityBlock) Clone() CapabilityBlock {
	out := b
	out.Executor.Skills = slices.Clone(b.Executor.Skills)
	out.Contract.IncludeRawSources = slices.Clone(b.Contract.IncludeRawSources)
	out.Contract.RequiredArtifacts = slices.Clone(b.Contract.RequiredArtifacts)
	out.Contract.OptionalArtifacts = slices.Clone(b.Contract.OptionalArtifacts)
	return out
}

// Built-in capability block IDs.
const (
	BlockGatherExternal = "gather.external-context"
	BlockAnalyzeRoot    = "analyze.root-cause"
	BlockAnalyzeDesign  = "analyze.design-plan"
	BlockGateConfirm    = "gate.confirm-plan"
	BlockImplCode       = "impl.code-change"
	BlockVerifyShell    = "verify.shell-checks"
	BlockVerifyReview   = "verify.code-review"
	BlockDeliverReply   = "deliver.reply-draft"
	BlockDeliverSyncExt = "deliver.sync-external"
)
