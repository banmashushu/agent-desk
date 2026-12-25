package view

import (
	"strings"

	"agent-desk/internal/blocks"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
	"agent-desk/locales"
)

func localizedBlockCategory(cat blocks.BlockCategory) string {
	switch cat {
	case blocks.CategoryGather:
		return locales.BlockCatGather()
	case blocks.CategoryAnalyze:
		return locales.BlockCatAnalyze()
	case blocks.CategoryImplement:
		return locales.BlockCatImplement()
	case blocks.CategoryVerify:
		return locales.BlockCatVerify()
	case blocks.CategoryGate:
		return locales.BlockCatGate()
	case blocks.CategoryDeliver:
		return locales.BlockCatDeliver()
	default:
		return string(cat)
	}
}

func localizedExecutorKind(k blocks.ExecutorKind) string {
	switch k {
	case blocks.ExecutorAgent:
		return locales.BlockExecAgent()
	case blocks.ExecutorShell:
		return locales.BlockExecShell()
	case blocks.ExecutorMCPAction:
		return locales.BlockExecMCP()
	case blocks.ExecutorHumanGate:
		return locales.BlockExecGate()
	default:
		return string(k)
	}
}

func localizedSideEffect(s blocks.SideEffectLevel) string {
	switch s {
	case blocks.SideEffectReadOnly:
		return locales.BlockEffectReadOnly()
	case blocks.SideEffectLocalWrite:
		return locales.BlockEffectLocalWrite()
	case blocks.SideEffectExternalWrite:
		return locales.BlockEffectExternalWrite()
	default:
		return string(s)
	}
}

func localizedArtifactKind(k dossier.ArtifactKind) string {
	switch k {
	case dossier.ArtifactContextBrief:
		return locales.ArtifactKindContextBrief()
	case dossier.ArtifactRootCause:
		return locales.ArtifactKindRootCause()
	case dossier.ArtifactDesignPlan:
		return locales.ArtifactKindDesignPlan()
	case dossier.ArtifactCodePatch:
		return locales.ArtifactKindCodePatch()
	case dossier.ArtifactTestReport:
		return locales.ArtifactKindTestReport()
	case dossier.ArtifactReviewFindings:
		return locales.ArtifactKindReviewFindings()
	case dossier.ArtifactReplyDraft:
		return locales.ArtifactKindReplyDraft()
	case dossier.ArtifactTicketUpdate:
		return locales.ArtifactKindTicketUpdate()
	default:
		return string(k)
	}
}

func localizedReplanAction(action string) string {
	switch strings.TrimSpace(action) {
	case "insert_steps":
		return locales.ReplanActionInsert()
	case "replace_remaining":
		return locales.ReplanActionReplace()
	case "pause_for_human":
		return locales.ReplanActionPause()
	default:
		return action
	}
}

func localizedDecisionAuthor(by string) string {
	if strings.EqualFold(strings.TrimSpace(by), "human") {
		return locales.DossierDecidedByHuman()
	}
	return by
}

func localizedPlaybookName(pb blocks.Playbook) string {
	if pb.Builtin {
		switch pb.ID {
		case "playbook:bugfix-triage":
			return locales.PlaybookBugfixName()
		case "playbook:feature-delivery":
			return locales.PlaybookFeatureName()
		case "playbook:readonly-investigation":
			return locales.PlaybookInvestigationName()
		case "playbook:code-review":
			return locales.PlaybookReviewName()
		}
	}
	return pb.Name
}

func localizedPlaybookDesc(pb blocks.Playbook) string {
	if pb.Builtin {
		switch pb.ID {
		case "playbook:bugfix-triage":
			return locales.PlaybookBugfixDesc()
		case "playbook:feature-delivery":
			return locales.PlaybookFeatureDesc()
		case "playbook:readonly-investigation":
			return locales.PlaybookInvestigationDesc()
		case "playbook:code-review":
			return locales.PlaybookReviewDesc()
		}
	}
	return pb.Description
}

func localizedBlockNameByID(id, fallback string) string {
	switch id {
	case blocks.BlockGatherExternal:
		return locales.BuiltinBlockGatherName()
	case blocks.BlockAnalyzeRoot:
		return locales.BuiltinBlockRootCauseName()
	case blocks.BlockAnalyzeDesign:
		return locales.BuiltinBlockDesignName()
	case blocks.BlockGateConfirm:
		return locales.BuiltinBlockGateName()
	case blocks.BlockImplCode:
		return locales.BuiltinBlockImplName()
	case blocks.BlockVerifyShell:
		return locales.BuiltinBlockVerifyShellName()
	case blocks.BlockVerifyReview:
		return locales.BuiltinBlockVerifyReviewName()
	case blocks.BlockDeliverReply:
		return locales.BuiltinBlockReplyDraftName()
	case blocks.BlockDeliverSyncExt:
		return locales.BuiltinBlockSyncExtName()
	default:
		return fallback
	}
}

func localizedBlockName(b blocks.CapabilityBlock) string {
	if b.Builtin {
		return localizedBlockNameByID(b.ID, b.Name)
	}
	return b.Name
}

func localizedBlockDesc(b blocks.CapabilityBlock) string {
	if b.Builtin {
		switch b.ID {
		case blocks.BlockGatherExternal:
			return locales.BuiltinBlockGatherDesc()
		case blocks.BlockAnalyzeRoot:
			return locales.BuiltinBlockRootCauseDesc()
		case blocks.BlockAnalyzeDesign:
			return locales.BuiltinBlockDesignDesc()
		case blocks.BlockGateConfirm:
			return locales.BuiltinBlockGateDesc()
		case blocks.BlockImplCode:
			return locales.BuiltinBlockImplDesc()
		case blocks.BlockVerifyShell:
			return locales.BuiltinBlockVerifyShellDesc()
		case blocks.BlockVerifyReview:
			return locales.BuiltinBlockVerifyReviewDesc()
		case blocks.BlockDeliverReply:
			return locales.BuiltinBlockReplyDraftDesc()
		case blocks.BlockDeliverSyncExt:
			return locales.BuiltinBlockSyncExtDesc()
		}
	}
	return b.Description
}

func localizedPlaybookStepLabel(st blocks.PlaybookStep, builtinBook bool) string {
	if builtinBook {
		return localizedBlockNameByID(st.BlockID, st.Title)
	}
	if strings.TrimSpace(st.Title) != "" {
		return st.Title
	}
	return localizedBlockNameByID(st.BlockID, st.BlockID)
}

func localizedPlanStepTitle(st dossier.PlanStep, plannerSource string) string {
	// For AI-authored steps keep the AI's task-specific title; for built-in
	// policy or heuristic steps dynamically localize by BlockID so live language
	// switching updates immediately.
	if st.AddedByPolicy != "" || plannerSource != "ai" {
		if loc := localizedBlockNameByID(st.BlockID, ""); loc != "" {
			return loc
		}
	}
	if strings.TrimSpace(st.Title) != "" {
		return st.Title
	}
	return localizedBlockNameByID(st.BlockID, st.BlockID)
}

func localizedPlanStepGoal(st dossier.PlanStep, blk blocks.CapabilityBlock, hasBlk bool, plannerSource string) string {
	if plannerSource != "ai" && hasBlk && blk.Builtin {
		if st.BlockID == blocks.BlockVerifyShell && strings.TrimSpace(st.CommandOverride) != "" {
			return locales.PolicyNoteVerifyAdded(st.CommandOverride)
		}
		return localizedBlockDesc(blk)
	}
	return strings.TrimSpace(st.Goal)
}

func localizedPlanRationale(plan dossier.ExecutionPlan, cat *blocks.CatalogStore) string {
	if plan.PlannerSource == "ai" {
		return strings.TrimSpace(plan.Rationale)
	}
	if plan.PlaybookID != "" && cat != nil {
		if pb, ok := cat.PlaybookByID(plan.PlaybookID); ok {
			return localizedPlaybookDesc(pb)
		}
	}
	raw := strings.TrimSpace(plan.Rationale)
	switch {
	case strings.HasPrefix(raw, "Bugfix plan:"):
		return locales.PlaybookBugfixDesc()
	case strings.HasPrefix(raw, "Read-only investigation plan:"):
		return locales.PlaybookInvestigationDesc()
	case strings.HasPrefix(raw, "Code review plan:"):
		return locales.PlaybookReviewDesc()
	case strings.HasPrefix(raw, "Feature plan:"):
		return locales.PlaybookFeatureDesc()
	case strings.HasPrefix(raw, "Communication plan:"):
		return locales.BuiltinBlockReplyDraftDesc()
	}
	return raw
}

func localizedPolicyNote(note string) string {
	switch {
	case strings.HasPrefix(note, "Enabled isolated git worktree"):
		return locales.PolicyNoteWorktree()
	case strings.HasPrefix(note, "Auto-added verification step (`"):
		rest := strings.TrimPrefix(note, "Auto-added verification step (`")
		if cmd, _, ok := strings.Cut(rest, "`)"); ok {
			return locales.PolicyNoteVerifyAdded(cmd)
		}
	case strings.HasPrefix(note, "No project test command detected"):
		return locales.PolicyNoteVerifySkipped()
	case strings.HasPrefix(note, "Auto-added human approval gate"):
		return locales.PolicyNoteGateExternal()
	case strings.HasPrefix(note, "Disabled shell verification step"):
		return locales.PolicyNoteVerifyDisabled()
	}
	return note
}

func localizedDossierPlatform(p todos.Platform) string {
	switch p {
	case todos.PlatformJira:
		return locales.TodosSourceJira()
	case todos.PlatformConfluence:
		return locales.TodosSourceConfluence()
	case todos.PlatformGitHub:
		return locales.TodosSourceGitHub()
	case todos.PlatformLinear:
		return locales.TodosSourceLinear()
	case todos.PlatformNotion:
		return locales.TodosSourceNotion()
	case todos.PlatformLink:
		return locales.TodosSourceLink()
	default:
		return string(p)
	}
}
