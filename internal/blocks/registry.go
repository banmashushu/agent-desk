package blocks

import (
	"fmt"
	"slices"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
)

// BuiltinBlocks returns Agent Desk's 8 core composable capability blocks.
func BuiltinBlocks() []CapabilityBlock {
	return []CapabilityBlock{
		{
			ID:          BlockGatherExternal,
			Name:        "Gather External Context",
			Category:    CategoryGather,
			Description: "Inspect linked Jira/Confluence/GitHub/Slack/Sentry references in read-only mode and synthesize a clean context brief.",
			WhenToUse:   "When the task includes external links, ticket IDs, chat threads, or incomplete requirements.",
			Builtin:     true,
			Executor: BlockExecutor{
				Kind:           ExecutorAgent,
				Provider:       agent.Claude,
				SystemGuidance: "Stay strictly read-only. Use available MCP connectors (Atlassian Jira/Confluence, GitHub, Slack, Linear, Notion, Sentry) or read-only CLI tools to pull full context from every linked source. Record verified findings via dossier_record_fact and save a structured context_brief via dossier_write_artifact.",
			},
			Boundary: BlockBoundary{
				PermissionCeiling: agent.PermissionPlan,
				SideEffect:        SideEffectReadOnly,
				Isolation:         IsolationNone,
				AllowNetwork:      true,
			},
			Contract: dossier.ProjectionContract{
				IncludeWorkingFacts:  true,
				IncludeSourceSummary: true,
				IncludeRawSources: []todos.Platform{
					todos.PlatformJira, todos.PlatformConfluence, todos.PlatformSlack,
					todos.PlatformWeCom, todos.PlatformFeishu, todos.PlatformDingTalk,
					todos.PlatformGitHub, todos.PlatformLinear, todos.PlatformNotion, todos.PlatformLink,
				},
				MaxContextTokens: 4500,
				ProducesArtifact: dossier.ArtifactContextBrief,
				CanUpdateFacts:   true,
			},
		},
		{
			ID:          BlockAnalyzeRoot,
			Name:        "Root-Cause Analysis",
			Category:    CategoryAnalyze,
			Description: "Trace bugs, errors, or regressions from symptoms to exact code lines and separate confirmed facts from hypotheses.",
			WhenToUse:   "When diagnosing a bug, crash, timeout, flaky test, or unexpected production behavior.",
			Builtin:     true,
			Executor: BlockExecutor{
				Kind:           ExecutorAgent,
				ProfileID:      "profile:analyst",
				Provider:       agent.Claude,
				SystemGuidance: "Stay read-only. Inspect code, git history, and logs systematically (use dossier_read for full artifacts/sources if needed). Record verified facts vs unverified hypotheses via dossier_record_fact, and save the structured root_cause report via dossier_write_artifact. If investigation reveals the remaining plan is no longer appropriate (e.g., not a code bug, or needs extra info), call plan_propose_replan to pivot cleanly.",
			},
			Boundary: BlockBoundary{
				PermissionCeiling: agent.PermissionPlan,
				SideEffect:        SideEffectReadOnly,
				Isolation:         IsolationNone,
			},
			Contract: dossier.ProjectionContract{
				IncludeWorkingFacts:  true,
				IncludeSourceSummary: true,
				OptionalArtifacts:    []dossier.ArtifactKind{dossier.ArtifactContextBrief},
				MaxContextTokens:     6000,
				ProducesArtifact:     dossier.ArtifactRootCause,
				CanUpdateFacts:       true,
			},
		},
		{
			ID:          BlockAnalyzeDesign,
			Name:        "Design & Implementation Plan",
			Category:    CategoryAnalyze,
			Description: "Read the codebase and produce a concise, concrete implementation plan covering affected files, edge cases, and test strategy.",
			WhenToUse:   "When building a new feature, non-trivial refactor, or multi-file change that benefits from upfront design.",
			Builtin:     true,
			Executor: BlockExecutor{
				Kind:           ExecutorAgent,
				Provider:       agent.Claude,
				SystemGuidance: "Stay read-only. Inspect affected packages and produce an actionable step-by-step plan citing exact files, interfaces, edge cases, and verification tests. Save the final plan via dossier_write_artifact(kind='design_plan').",
			},
			Boundary: BlockBoundary{
				PermissionCeiling: agent.PermissionPlan,
				SideEffect:        SideEffectReadOnly,
				Isolation:         IsolationNone,
			},
			Contract: dossier.ProjectionContract{
				IncludeWorkingFacts:  true,
				IncludeSourceSummary: true,
				OptionalArtifacts:    []dossier.ArtifactKind{dossier.ArtifactContextBrief, dossier.ArtifactRootCause},
				MaxContextTokens:     6000,
				ProducesArtifact:     dossier.ArtifactDesignPlan,
				CanUpdateFacts:       true,
			},
		},
		{
			ID:          BlockGateConfirm,
			Name:        "Human Approval Checkpoint",
			Category:    CategoryGate,
			Description: "Pause execution for human review and decision before high-impact code changes or external actions.",
			WhenToUse:   "Before executing a non-trivial implementation plan, risky change, or external write-back.",
			Builtin:     true,
			Executor: BlockExecutor{
				Kind: ExecutorHumanGate,
			},
			Boundary: BlockBoundary{
				PermissionCeiling:     agent.PermissionPlan,
				SideEffect:            SideEffectReadOnly,
				Isolation:             IsolationNone,
				RequiresHumanApproval: true,
			},
			Contract: dossier.ProjectionContract{
				IncludeWorkingFacts: true,
				OptionalArtifacts:   []dossier.ArtifactKind{dossier.ArtifactRootCause, dossier.ArtifactDesignPlan, dossier.ArtifactReplyDraft},
			},
		},
		{
			ID:          BlockImplCode,
			Name:        "Implement Code & Tests",
			Category:    CategoryImplement,
			Description: "Apply targeted code changes and focused regression/unit tests in an isolated git worktree.",
			WhenToUse:   "When the task requires editing source code or adding tests.",
			Builtin:     true,
			Executor: BlockExecutor{
				Kind:           ExecutorAgent,
				Provider:       agent.Codex,
				SystemGuidance: "Implement the agreed fix/feature cleanly with minimal scope creep. Use dossier_read to inspect upstream root_cause/design_plan artifacts in full when needed. Add concise regression tests, summarize changed files via dossier_write_artifact(kind='code_patch'), and queue any reusable project pitfalls via dossier_propose_memory.",
			},
			Boundary: BlockBoundary{
				PermissionCeiling: agent.PermissionEdit,
				SideEffect:        SideEffectLocalWrite,
				Isolation:         IsolationSharedWorktree,
			},
			Contract: dossier.ProjectionContract{
				IncludeWorkingFacts:  true,
				IncludeSourceSummary: true,
				OptionalArtifacts:    []dossier.ArtifactKind{dossier.ArtifactContextBrief, dossier.ArtifactRootCause, dossier.ArtifactDesignPlan},
				MaxContextTokens:     7000,
				ProducesArtifact:     dossier.ArtifactCodePatch,
				CanUpdateFacts:       true,
				CanProposeMemory:     true,
			},
		},
		{
			ID:          BlockVerifyShell,
			Name:        "Automated Checks & Tests",
			Category:    CategoryVerify,
			Description: "Run deterministic project test/build/lint commands to verify the change passes without regressions.",
			WhenToUse:   "After code modifications to verify build and test health deterministically.",
			Builtin:     true,
			Executor: BlockExecutor{
				Kind:       ExecutorShell,
				TimeoutSec: 300,
			},
			Boundary: BlockBoundary{
				PermissionCeiling: agent.PermissionPlan,
				SideEffect:        SideEffectReadOnly,
				Isolation:         IsolationSharedWorktree,
			},
			Contract: dossier.ProjectionContract{
				ProducesArtifact: dossier.ArtifactTestReport,
			},
		},
		{
			ID:          BlockVerifyReview,
			Name:        "Independent Code Review",
			Category:    CategoryVerify,
			Description: "Review git diffs with a read-only reviewer engine to catch correctness bugs, races, security issues, and missing tests.",
			WhenToUse:   "After implementation for medium/high-risk changes or when reviewing an existing PR/branch.",
			Builtin:     true,
			Executor: BlockExecutor{
				Kind:           ExecutorAgent,
				ProfileID:      "profile:reviewer",
				Provider:       agent.Claude,
				SystemGuidance: "Stay strictly read-only. Inspect git diff and touched files, prioritizing correctness, concurrency, security, and edge cases with exact file:line citations.",
			},
			Boundary: BlockBoundary{
				PermissionCeiling: agent.PermissionPlan,
				SideEffect:        SideEffectReadOnly,
				Isolation:         IsolationSharedWorktree,
			},
			Contract: dossier.ProjectionContract{
				IncludeWorkingFacts: true,
				OptionalArtifacts:   []dossier.ArtifactKind{dossier.ArtifactDesignPlan, dossier.ArtifactCodePatch, dossier.ArtifactTestReport},
				MaxContextTokens:    6000,
				ProducesArtifact:    dossier.ArtifactReviewFindings,
			},
		},
		{
			ID:          BlockDeliverReply,
			Name:        "Draft Stakeholder Reply / Update",
			Category:    CategoryDeliver,
			Description: "Draft a concise, ready-to-send status update for Slack, WeCom, Jira, or PR comments summarizing findings and verification.",
			WhenToUse:   "When the task came from a chat thread, stakeholder, or ticket that needs a clear reply or summary.",
			Builtin:     true,
			Executor: BlockExecutor{
				Kind:           ExecutorAgent,
				Provider:       agent.Claude,
				SystemGuidance: "Stay read-only. Draft a concise, actionable reply in the same language as the original request. Do not send messages directly; output the ready-to-copy draft for human review.",
			},
			Boundary: BlockBoundary{
				PermissionCeiling: agent.PermissionPlan,
				SideEffect:        SideEffectReadOnly,
				Isolation:         IsolationNone,
			},
			Contract: dossier.ProjectionContract{
				IncludeWorkingFacts:  true,
				IncludeSourceSummary: true,
				OptionalArtifacts:    []dossier.ArtifactKind{dossier.ArtifactRootCause, dossier.ArtifactCodePatch, dossier.ArtifactTestReport, dossier.ArtifactReviewFindings},
				MaxContextTokens:     4000,
				ProducesArtifact:     dossier.ArtifactReplyDraft,
			},
		},
		{
			ID:          BlockDeliverSyncExt,
			Name:        "Sync Update to External Platform",
			Category:    CategoryDeliver,
			Description: "Post an approved status update or comment back to Jira, GitHub, Linear, or Slack using connected MCP connectors.",
			WhenToUse:   "When the user explicitly wants the verified outcome written back to an external tracker or channel (always gated by human approval).",
			Builtin:     true,
			Executor: BlockExecutor{
				Kind:           ExecutorAgent,
				Provider:       agent.Claude,
				SystemGuidance: "Only execute after human approval gate confirmation. Use connected MCP connectors (Atlassian Jira, GitHub, Slack, Linear) to write back the approved summary/links, and record the exact external write result via dossier_write_artifact(kind='ticket_update').",
			},
			Boundary: BlockBoundary{
				PermissionCeiling:     agent.PermissionAsk,
				SideEffect:            SideEffectExternalWrite,
				Isolation:             IsolationNone,
				RequiresHumanApproval: true,
				AllowNetwork:          true,
			},
			Contract: dossier.ProjectionContract{
				IncludeWorkingFacts:  true,
				IncludeSourceSummary: true,
				OptionalArtifacts:    []dossier.ArtifactKind{dossier.ArtifactReplyDraft, dossier.ArtifactRootCause, dossier.ArtifactCodePatch, dossier.ArtifactTestReport},
				MaxContextTokens:     4000,
				ProducesArtifact:     dossier.ArtifactTicketUpdate,
			},
		},
	}
}

// Registry resolves built-in and custom CapabilityBlocks by ID.
type Registry struct {
	order  []string
	blocks map[string]CapabilityBlock
}

// NewRegistry builds a registry seeded with BuiltinBlocks plus optional custom
// blocks (custom blocks with matching IDs override built-ins).
func NewRegistry(custom ...CapabilityBlock) *Registry {
	r := &Registry{blocks: map[string]CapabilityBlock{}}
	for _, b := range BuiltinBlocks() {
		r.register(b)
	}
	for _, b := range custom {
		if strings.TrimSpace(b.ID) == "" {
			continue
		}
		r.register(b)
	}
	return r
}

func (r *Registry) register(b CapabilityBlock) {
	if _, exists := r.blocks[b.ID]; !exists {
		r.order = append(r.order, b.ID)
	}
	r.blocks[b.ID] = b.Clone()
}

// Get returns a copy of the block with ID id.
func (r *Registry) Get(id string) (CapabilityBlock, bool) {
	if r == nil {
		return CapabilityBlock{}, false
	}
	b, ok := r.blocks[strings.TrimSpace(id)]
	if !ok {
		return CapabilityBlock{}, false
	}
	return b.Clone(), true
}

// List returns all registered blocks in deterministic order.
func (r *Registry) List() []CapabilityBlock {
	if r == nil {
		return nil
	}
	out := make([]CapabilityBlock, 0, len(r.order))
	for _, id := range r.order {
		if b, ok := r.blocks[id]; ok {
			out = append(out, b.Clone())
		}
	}
	return out
}

// CatalogForPrompt formats a concise catalog of available blocks for the AI Planner.
func (r *Registry) CatalogForPrompt() string {
	var b strings.Builder
	for _, blk := range r.List() {
		fmt.Fprintf(&b, "- %s (%s | %s | side_effect=%s): %s When to use: %s\n",
			blk.ID, blk.Name, blk.Executor.Kind, blk.Boundary.SideEffect, blk.Description, blk.WhenToUse)
	}
	return strings.TrimSpace(b.String())
}

// AllowedIDs returns all valid block IDs.
func (r *Registry) AllowedIDs() []string {
	if r == nil {
		return nil
	}
	return slices.Clone(r.order)
}
