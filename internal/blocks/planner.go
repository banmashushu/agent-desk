package blocks

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/dossier"
)

// PromptFunc runs a lightweight, tool-free AI completion for plan synthesis.
type PromptFunc func(ctx context.Context, prompt string) (string, error)

// ProposeRequest supplies the inputs for AI-assisted dynamic plan synthesis.
type ProposeRequest struct {
	Dossier             dossier.TaskDossier
	AvailableProviders  []agent.Provider
	AvailableSkills     []agent.Skill
	Playbooks           []Playbook
	PreferredPlaybookID string
	Policy              PolicyContext
	UserHint            string
}

// Planner synthesizes dynamic ExecutionPlans from a TaskDossier and the
// available CapabilityBlock catalog, always finishing with PolicyEngine enforcement.
type Planner struct {
	Registry *Registry
	Catalog  *CatalogStore
	RunAI    PromptFunc
	Now      func() time.Time
}

// EffectiveRegistry returns the live Registry from Catalog when attached,
// falling back to p.Registry or BuiltinBlocks.
func (p *Planner) EffectiveRegistry() *Registry {
	if p != nil && p.Catalog != nil {
		return p.Catalog.Registry()
	}
	if p != nil && p.Registry != nil {
		return p.Registry
	}
	return NewRegistry()
}

type aiPlanPayload struct {
	Rationale string         `json:"rationale"`
	Worktree  bool           `json:"worktree"`
	Steps     []aiStepChoice `json:"steps"`
}

type aiStepChoice struct {
	ID          string   `json:"id"`
	BlockID     string   `json:"blockId"`
	Title       string   `json:"title"`
	Goal        string   `json:"goal"`
	Provider    string   `json:"provider,omitempty"`
	DependsOn   []string `json:"dependsOn,omitempty"`
	ExtraSkills []string `json:"extraSkills,omitempty"`
}

// ProposePlan asks the configured AI planner (or falls back to deterministic
// heuristics when AI is unavailable or returns unusable JSON) to assemble a
// tailored ExecutionPlan, then applies project Policy invariants.
func (p *Planner) ProposePlan(ctx context.Context, req ProposeRequest) (dossier.ExecutionPlan, error) {
	reg := p.EffectiveRegistry()
	now := time.Now()
	if p != nil && p.Now != nil {
		now = p.Now()
	}
	playbooks := req.Playbooks
	if len(playbooks) == 0 && p != nil && p.Catalog != nil {
		playbooks = p.Catalog.Playbooks()
	}
	if len(playbooks) == 0 {
		playbooks = BuiltinPlaybooks()
	}

	var plan dossier.ExecutionPlan
	var err error
	if p != nil && p.RunAI != nil {
		prompt := BuildPlannerPromptWithPlaybooks(req.Dossier, reg, req.AvailableProviders, req.AvailableSkills, playbooks, req.PreferredPlaybookID, req.UserHint)
		raw, callErr := p.RunAI(ctx, prompt)
		if callErr == nil {
			if parsed, parseErr := parseAIPlanJSON(raw, req.Dossier.ID, reg, req.AvailableProviders, now); parseErr == nil {
				plan = parsed
				plan.PlaybookID = req.PreferredPlaybookID
				plan.PlannerSource = "ai"
			} else {
				err = parseErr
			}
		} else {
			err = callErr
		}
	}

	if len(plan.Steps) == 0 {
		if req.PreferredPlaybookID != "" {
			for _, pb := range playbooks {
				if pb.ID == req.PreferredPlaybookID {
					plan = planFromPlaybook(req.Dossier, pb, reg, req.AvailableProviders, now)
					break
				}
			}
		}
		if len(plan.Steps) == 0 {
			plan = HeuristicPlan(req.Dossier, reg, req.AvailableProviders, now)
		}
		if err != nil {
			plan.PlannerSource = "heuristic_fallback"
		} else {
			plan.PlannerSource = "heuristic"
		}
	}

	plan = ApplyPolicies(plan, reg, req.Policy)
	return plan, nil
}

// BuildPlannerPrompt constructs the compact JSON-only synthesis prompt for the AI Planner.
func BuildPlannerPrompt(
	d dossier.TaskDossier,
	reg *Registry,
	providers []agent.Provider,
	skills []agent.Skill,
	userHint string,
) string {
	return BuildPlannerPromptWithPlaybooks(d, reg, providers, skills, nil, "", userHint)
}

// BuildPlannerPromptWithPlaybooks constructs the Planner prompt including
// non-binding soft Playbook suggestions.
func BuildPlannerPromptWithPlaybooks(
	d dossier.TaskDossier,
	reg *Registry,
	providers []agent.Provider,
	skills []agent.Skill,
	playbooks []Playbook,
	preferredPlaybookID string,
	userHint string,
) string {
	var b strings.Builder
	b.WriteString("You are Agent Desk's Dynamic Task Planner.\n")
	b.WriteString("Given a TaskDossier and the available CapabilityBlocks, select ONLY the minimal set of blocks needed to complete this task effectively.\n")
	b.WriteString("Do NOT over-engineer simple tasks: e.g., a pure investigation or question only needs gather/analyze/reply blocks, not code editing.\n\n")

	b.WriteString("## Task Dossier\n")
	fmt.Fprintf(&b, "- Goal: %s\n", strings.TrimSpace(d.Facts.Goal))
	if d.Facts.TaskKind != "" {
		fmt.Fprintf(&b, "- Inferred Kind: %s\n", d.Facts.TaskKind)
	}
	if d.Workspace.ProjectDir != "" {
		fmt.Fprintf(&b, "- Project Dir: %s\n", d.Workspace.ProjectDir)
	}
	if len(d.Facts.ConfirmedFacts) > 0 {
		b.WriteString("- Notes / Confirmed Facts:\n")
		for _, f := range d.Facts.ConfirmedFacts {
			fmt.Fprintf(&b, "  * %s\n", strings.TrimSpace(f.Statement))
		}
	}
	if len(d.Facts.Constraints) > 0 {
		b.WriteString("- Constraints:\n")
		for _, c := range d.Facts.Constraints {
			fmt.Fprintf(&b, "  * %s\n", strings.TrimSpace(c))
		}
	}
	if len(d.Sources) > 0 {
		b.WriteString("- External Sources:\n")
		for _, src := range d.Sources {
			fmt.Fprintf(&b, "  * [%s] %s %s\n", src.Platform, src.URI, strings.TrimSpace(src.Summary))
		}
	}
	if hint := strings.TrimSpace(userHint); hint != "" {
		fmt.Fprintf(&b, "- User Extra Guidance: %s\n", hint)
	}

	b.WriteString("\n## Available CapabilityBlocks (you MUST only pick blockId from this list)\n")
	b.WriteString(reg.CatalogForPrompt())
	b.WriteByte('\n')

	if pbSection := FormatPlaybooksForPrompt(playbooks, preferredPlaybookID, d.Facts.TaskKind); pbSection != "" {
		b.WriteString("\n## Soft Playbook References (non-binding starting recipes — adapt, add, or skip steps freely based on actual task context)\n")
		b.WriteString(pbSection)
		b.WriteByte('\n')
	}

	if len(providers) > 0 {
		names := make([]string, 0, len(providers))
		for _, pr := range providers {
			names = append(names, string(pr))
		}
		fmt.Fprintf(&b, "\n## Available AI Providers\n%s\n", strings.Join(names, ", "))
	}

	if len(skills) > 0 {
		b.WriteString("\n## Available Skills (optional: mount relevant skill names in extraSkills)\n")
		limit := min(len(skills), 20)
		for _, sk := range skills[:limit] {
			fmt.Fprintf(&b, "- %s: %s\n", sk.Name, strings.TrimSpace(sk.Description))
		}
	}

	b.WriteString(`
## Output Format
Write "rationale", "title", and "goal" in the same language as the Task Dossier / User Guidance (Simplified Chinese if Chinese, otherwise English).
Return ONLY valid JSON (no markdown fences, no commentary outside JSON) with this exact shape:
{
  "rationale": "1-2 sentences explaining why these blocks were chosen",
  "worktree": true,
  "steps": [
    {
      "id": "s1",
      "blockId": "analyze.root-cause",
      "title": "Short step title",
      "goal": "Specific actionable objective for this step",
      "provider": "claude",
      "dependsOn": [],
      "extraSkills": []
    }
  ]
}
`)
	return b.String()
}

func parseAIPlanJSON(raw, dossierID string, reg *Registry, available []agent.Provider, now time.Time) (dossier.ExecutionPlan, error) {
	cleaned := extractJSONObject(raw)
	if cleaned == "" {
		return dossier.ExecutionPlan{}, fmt.Errorf("planner: no JSON object found in response")
	}
	var payload aiPlanPayload
	if err := json.Unmarshal([]byte(cleaned), &payload); err != nil {
		return dossier.ExecutionPlan{}, fmt.Errorf("planner: parse JSON: %w", err)
	}
	if len(payload.Steps) == 0 {
		return dossier.ExecutionPlan{}, fmt.Errorf("planner: response contained no steps")
	}

	steps := make([]dossier.PlanStep, 0, len(payload.Steps))
	validIDs := map[string]bool{}
	for i, s := range payload.Steps {
		blk, ok := reg.Get(s.BlockID)
		if !ok {
			continue
		}
		id := strings.TrimSpace(s.ID)
		if id == "" || validIDs[id] {
			id = fmt.Sprintf("s%d", i+1)
		}
		validIDs[id] = true

		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = blk.Name
		}
		goal := strings.TrimSpace(s.Goal)
		if goal == "" {
			goal = blk.Description
		}
		var prov agent.Provider
		if pr := agent.Provider(strings.TrimSpace(s.Provider)); pr != "" {
			if len(available) == 0 || slices.Contains(available, pr) {
				prov = pr
			}
		}
		steps = append(steps, dossier.PlanStep{
			ID:               id,
			BlockID:          blk.ID,
			Title:            title,
			Goal:             goal,
			ProviderOverride: prov,
			DependsOn:        slices.Clone(s.DependsOn),
			ExtraSkills:      slices.Clone(s.ExtraSkills),
			Enabled:          true,
			Status:           dossier.StepPending,
		})
	}
	if len(steps) == 0 {
		return dossier.ExecutionPlan{}, fmt.Errorf("planner: no valid capability blocks in response")
	}

	// Sanitize dependencies so every DependsOn points to an earlier valid step ID.
	seen := map[string]bool{}
	for i := range steps {
		var cleanDeps []string
		for _, dep := range steps[i].DependsOn {
			dep = strings.TrimSpace(dep)
			if seen[dep] && !slices.Contains(cleanDeps, dep) {
				cleanDeps = append(cleanDeps, dep)
			}
		}
		// If the AI omitted dependencies on later non-root steps, keep explicit
		// empty deps only on index 0; chain sequential fallback when none specified
		// on steps that consume upstream artifacts.
		if len(cleanDeps) == 0 && i > 0 && len(steps[i].DependsOn) == 0 {
			cleanDeps = []string{steps[i-1].ID}
		}
		steps[i].DependsOn = cleanDeps
		seen[steps[i].ID] = true
	}

	return dossier.ExecutionPlan{
		DossierID: dossierID,
		Revision:  1,
		Status:    dossier.PlanProposed,
		Rationale: strings.TrimSpace(payload.Rationale),
		Worktree:  payload.Worktree,
		Steps:     steps,
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}

// HeuristicPlan builds a sensible default ExecutionPlan without calling an LLM,
// tailored to the dossier's TaskKind and external sources.
func HeuristicPlan(d dossier.TaskDossier, reg *Registry, available []agent.Provider, now time.Time) dossier.ExecutionPlan {
	if reg == nil {
		reg = NewRegistry()
	}
	if now.IsZero() {
		now = time.Now()
	}
	hasExternalLink := false
	hasChatSource := false
	for _, src := range d.Sources {
		if strings.TrimSpace(src.URI) != "" {
			hasExternalLink = true
		}
		switch src.Platform {
		case "slack", "wecom", "feishu", "dingtalk", "wechat", "chat", "jira":
			hasChatSource = true
		}
	}

	var steps []dossier.PlanStep
	add := func(blockID, title, goal string, deps ...string) string {
		blk, ok := reg.Get(blockID)
		if !ok {
			return ""
		}
		id := fmt.Sprintf("s%d", len(steps)+1)
		if title == "" {
			title = blk.Name
		}
		var prov agent.Provider
		if blk.Executor.Kind == ExecutorAgent {
			prov = pickProvider(blk.Executor.Provider, available)
		}
		steps = append(steps, dossier.PlanStep{
			ID:               id,
			BlockID:          blk.ID,
			Title:            title,
			Goal:             goal,
			ProviderOverride: prov,
			DependsOn:        deps,
			Enabled:          true,
			Status:           dossier.StepPending,
		})
		return id
	}

	var prev string
	if hasExternalLink {
		prev = add(BlockGatherExternal, "Gather External Context", "Inspect all linked tickets, docs, and threads to gather complete requirements and evidence.")
	}

	var rationale string
	worktree := false
	switch d.Facts.TaskKind {
	case dossier.TaskBugfix:
		rationale = "Bugfix plan: locate the exact root cause read-only first, confirm the fix direction, implement in an isolated worktree, then verify."
		worktree = true
		if prev != "" {
			prev = add(BlockAnalyzeRoot, "Locate Root Cause", "Trace the symptom to exact files/lines and separate confirmed facts from hypotheses.", prev)
		} else {
			prev = add(BlockAnalyzeRoot, "Locate Root Cause", "Trace the symptom to exact files/lines and separate confirmed facts from hypotheses.")
		}
		prev = add(BlockGateConfirm, "Confirm Fix Plan", "Review the root-cause findings before modifying code.", prev)
		prev = add(BlockImplCode, "Implement Fix & Regression Test", "Apply the smallest safe fix and add a focused regression test.", prev)
	case dossier.TaskInvestigation:
		rationale = "Read-only investigation plan: gather evidence, trace root cause, and prepare a clear summary reply without modifying code."
		if prev != "" {
			prev = add(BlockAnalyzeRoot, "Investigate & Analyze", "Investigate the issue read-only and document confirmed facts, evidence, and recommended next steps.", prev)
		} else {
			prev = add(BlockAnalyzeRoot, "Investigate & Analyze", "Investigate the issue read-only and document confirmed facts, evidence, and recommended next steps.")
		}
		hasChatSource = true
	case dossier.TaskReview:
		rationale = "Code review plan: inspect current changes read-only for correctness, concurrency, and edge cases."
		if prev != "" {
			prev = add(BlockVerifyReview, "Review Code Changes", "Inspect the diff for bugs, regressions, security issues, and test gaps.", prev)
		} else {
			prev = add(BlockVerifyReview, "Review Code Changes", "Inspect the diff for bugs, regressions, security issues, and test gaps.")
		}
	case dossier.TaskComm:
		rationale = "Communication plan: synthesize task context and draft a clear stakeholder reply."
		hasChatSource = true
	default:
		rationale = "Feature plan: design the change read-only, pause for human confirmation, implement cleanly in a worktree, then review."
		worktree = true
		if prev != "" {
			prev = add(BlockAnalyzeDesign, "Design Implementation Plan", "Inspect affected packages and outline files, edge cases, and tests.", prev)
		} else {
			prev = add(BlockAnalyzeDesign, "Design Implementation Plan", "Inspect affected packages and outline files, edge cases, and tests.")
		}
		prev = add(BlockGateConfirm, "Confirm Design Plan", "Approve the implementation plan before editing code.", prev)
		prev = add(BlockImplCode, "Implement Feature & Tests", "Implement the approved design and add unit tests.", prev)
		prev = add(BlockVerifyReview, "Independent Code Review", "Review the diff for correctness, edge cases, and missing tests.", prev)
	}

	if hasChatSource {
		if prev != "" {
			add(BlockDeliverReply, "Draft Stakeholder Reply", "Summarize findings, changes, and verification into a concise reply draft.", prev)
		} else {
			add(BlockDeliverReply, "Draft Stakeholder Reply", "Summarize the context into a concise reply draft.")
		}
	}

	return dossier.ExecutionPlan{
		DossierID: d.ID,
		Revision:  1,
		Status:    dossier.PlanProposed,
		Rationale: rationale,
		Worktree:  worktree,
		Steps:     steps,
		CreatedAt: now,
		UpdatedAt: now,
	}
}

func pickProvider(preferred agent.Provider, available []agent.Provider) agent.Provider {
	if len(available) == 0 {
		return preferred
	}
	if preferred != "" && slices.Contains(available, preferred) {
		return preferred
	}
	return available[0]
}

func planFromPlaybook(d dossier.TaskDossier, pb Playbook, reg *Registry, available []agent.Provider, now time.Time) dossier.ExecutionPlan {
	var steps []dossier.PlanStep
	var prev string
	for _, ps := range pb.RecommendedBlocks {
		blk, ok := reg.Get(ps.BlockID)
		if !ok {
			continue
		}
		id := fmt.Sprintf("s%d", len(steps)+1)
		title := strings.TrimSpace(ps.Title)
		if title == "" {
			title = blk.Name
		}
		goal := strings.TrimSpace(ps.GoalHint)
		if goal == "" {
			goal = blk.Description
		}
		var prov agent.Provider
		if blk.Executor.Kind == ExecutorAgent {
			prov = pickProvider(blk.Executor.Provider, available)
		}
		var deps []string
		if prev != "" {
			deps = []string{prev}
		}
		steps = append(steps, dossier.PlanStep{
			ID:               id,
			BlockID:          blk.ID,
			Title:            title,
			Goal:             goal,
			ProviderOverride: prov,
			DependsOn:        deps,
			ExtraSkills:      slices.Clone(ps.ExtraSkills),
			Enabled:          true,
			Status:           dossier.StepPending,
		})
		prev = id
	}
	return dossier.ExecutionPlan{
		DossierID:  d.ID,
		PlaybookID: pb.ID,
		Revision:   1,
		Status:     dossier.PlanProposed,
		Rationale:  fmt.Sprintf("Based on soft playbook %q: %s", pb.Name, pb.Description),
		Worktree:   pb.Worktree,
		Steps:      steps,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
}

func extractJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip markdown ```json ... ``` fences if present.
	if idx := strings.Index(s, "```"); idx >= 0 {
		rest := s[idx+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			s = strings.TrimSpace(rest[:end])
		}
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return ""
	}
	return strings.TrimSpace(s[start : end+1])
}
