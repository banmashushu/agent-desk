package blocks

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
)

// CompileOptions configures compiling an ExecutionPlan + TaskDossier into a
// workflow.Engine-compatible CustomGraph.
type CompileOptions struct {
	Dossier            dossier.TaskDossier
	Plan               dossier.ExecutionPlan
	Registry           *Registry
	AvailableProviders []agent.Provider
	AvailableSkills    []agent.Skill
	PinnedMemories     []config.MemoryEntry
	ReadArtifact       func(dossierID, artifactID string) (string, error)
	ReadSourceRaw      func(dossierID, relPath string) (string, error)
}

// CompileToWorkflowGraph compiles an editable ExecutionPlan into a validated
// config.WorkflowGraph (meant to be launched with CustomGraph: true) so Phase 1
// reuses workflow.Engine's worktrees, quota routing, gates, and run monitor.
func CompileToWorkflowGraph(opts CompileOptions) (config.WorkflowGraph, error) {
	reg := opts.Registry
	if reg == nil {
		reg = NewRegistry()
	}

	enabled := make([]dossier.PlanStep, 0, len(opts.Plan.Steps))
	enabledIDs := map[string]bool{}
	for _, st := range opts.Plan.Steps {
		if !st.Enabled || st.Status == dossier.StepSkipped {
			continue
		}
		if _, ok := reg.Get(st.BlockID); !ok {
			return config.WorkflowGraph{}, fmt.Errorf("blocks: unknown block %q in step %q", st.BlockID, st.ID)
		}
		enabled = append(enabled, st)
		enabledIDs[st.ID] = true
	}
	if len(enabled) == 0 {
		return config.WorkflowGraph{}, errors.New("blocks: execution plan has no enabled steps")
	}

	name := strings.TrimSpace(opts.Dossier.Facts.Goal)
	if name == "" {
		name = "Smart Plan"
	}
	if len([]rune(name)) > 64 {
		name = string([]rune(name)[:64]) + "..."
	}

	nodes := []config.WorkflowNode{
		{
			ID:    "in",
			Kind:  config.NodeInput,
			Title: "Task Dossier",
			X:     40,
			Y:     120,
		},
	}
	var edges []config.WorkflowEdge
	edgeIdx := 0
	blockByStepID := make(map[string]CapabilityBlock, len(enabled))
	for _, st := range enabled {
		if blk, ok := reg.Get(st.BlockID); ok {
			blockByStepID[st.ID] = blk
		}
	}
	addEdge := func(from, to string) {
		edgeIdx++
		cond := config.EdgeAlways
		if fromBlk, ok := blockByStepID[from]; ok {
			if fromBlk.Category == CategoryVerify || fromBlk.Executor.Kind == ExecutorShell {
				cond = config.EdgeOnSuccess
			}
		}
		edges = append(edges, config.WorkflowEdge{
			ID:        fmt.Sprintf("e%d", edgeIdx),
			From:      from,
			To:        to,
			Condition: cond,
		})
	}

	// Build a lookup of available skills by lowercase name.
	skillByName := make(map[string]agent.Skill, len(opts.AvailableSkills))
	for _, sk := range opts.AvailableSkills {
		skillByName[strings.ToLower(strings.TrimSpace(sk.Name))] = sk
	}

	for i, st := range enabled {
		blk, _ := reg.Get(st.BlockID)
		node := config.WorkflowNode{
			ID:          st.ID,
			Title:       st.Title,
			BlockID:     blk.ID,
			BlockGoal:   st.Goal,
			ExtraSkills: slices.Clone(st.ExtraSkills),
			X:           float32(320 + i*280),
			Y:           120,
		}
		if strings.TrimSpace(node.Title) == "" {
			node.Title = blk.Name
		}

		switch blk.Executor.Kind {
		case ExecutorHumanGate:
			node.Kind = config.NodeGate
			node.Prompt = st.Goal
		case ExecutorShell:
			node.Kind = config.NodeShell
			cmd := strings.TrimSpace(st.CommandOverride)
			if cmd == "" {
				cmd = strings.TrimSpace(blk.Executor.Command)
			}
			if cmd == "" {
				return config.WorkflowGraph{}, fmt.Errorf("blocks: shell step %q (%s) has no command", st.ID, blk.ID)
			}
			node.Command = cmd
		default:
			node.Kind = config.NodeAgent
			prov := st.ProviderOverride
			if prov == "" {
				prov = pickProvider(blk.Executor.Provider, opts.AvailableProviders)
			}
			node.Provider = string(prov)
			if st.ModelOverride != "" {
				node.Model = st.ModelOverride
			} else if blk.Executor.Model != "" {
				node.Model = blk.Executor.Model
			}
			node.Effort = blk.Executor.Effort
			node.Profile = blk.Executor.ProfileID
			perm, planMode := resolveBlockNodePermission(opts.Plan.Permission, blk)
			if perm != "" {
				node.Permission = string(perm)
			}
			node.PlanMode = planMode
			if blk.Boundary.Isolation == IsolationEphemeralWorktree {
				node.Worktree = true
			}

			mounted := resolveMountedSkills(blk.Executor.Skills, st.ExtraSkills, skillByName)
			projected := dossier.ProjectContext(opts.Dossier, blk.Contract, dossier.ProjectOptions{
				StepGoal:       st.Goal,
				BlockGuidance:  blk.Executor.SystemGuidance,
				MountedSkills:  mounted,
				PinnedMemories: opts.PinnedMemories,
				ReadArtifact:   opts.ReadArtifact,
				ReadSourceRaw:  opts.ReadSourceRaw,
			})
			// Preserve live upstream handoff across steps in the same run until
			// Phase 2 structured dossier MCP tools land.
			node.Prompt = projected + "\n\n## Upstream Step Output (current run)\n{{upstream}}"
		}
		nodes = append(nodes, node)

		// Connect dependencies (skipping any disabled steps by falling back to
		// the nearest preceding enabled step or root input). Perform transitive
		// reduction so a direct edge like impl -> deliver does not bypass a
		// stricter impl -> verify (EdgeOnSuccess) -> deliver chain.
		var validDeps []string
		for _, dep := range st.DependsOn {
			if enabledIDs[dep] && !slices.Contains(validDeps, dep) {
				validDeps = append(validDeps, dep)
			}
		}
		if len(validDeps) > 1 {
			reduced := make([]string, 0, len(validDeps))
			for _, u := range validDeps {
				redundant := false
				for _, v := range validDeps {
					if u == v {
						continue
					}
					if enabledStepAncestors(enabled, v)[u] {
						redundant = true
						break
					}
				}
				if !redundant {
					reduced = append(reduced, u)
				}
			}
			validDeps = reduced
		}
		if len(validDeps) == 0 {
			if i == 0 {
				addEdge("in", st.ID)
			} else {
				// If original step explicitly depended on a now-disabled step,
				// chain from the previous enabled step so execution order stays intact.
				if len(st.DependsOn) > 0 {
					addEdge(enabled[i-1].ID, st.ID)
				} else {
					addEdge("in", st.ID)
				}
			}
		} else {
			for _, dep := range validDeps {
				addEdge(dep, st.ID)
			}
		}
	}

	g := config.WorkflowGraph{
		ID:          "smart-plan:" + opts.Plan.ID,
		Name:        name,
		Description: opts.Plan.Rationale,
		Worktree:    opts.Plan.Worktree,
		Nodes:       nodes,
		Edges:       edges,
	}
	if config.WorkflowHasCycle(g) {
		return config.WorkflowGraph{}, errors.New("blocks: compiled graph contains a cycle")
	}
	config.AutoLayoutWorkflow(&g)
	return g, nil
}

func resolveBlockNodePermission(planPerm agent.Permission, blk CapabilityBlock) (agent.Permission, bool) {
	readOnly := blk.Boundary.SideEffect == SideEffectReadOnly
	switch planPerm {
	case "":
		// Default: inherit each provider's configured permission from Settings
		// (resolved by workflow.Engine via DefaultPermission for the actual
		// provider running the node), while keeping orthogonal PlanMode on
		// read-only blocks for providers that support it (e.g. Codex).
		return "", readOnly
	case agent.PermissionAuto:
		return agent.PermissionAuto, readOnly
	case agent.PermissionEdit:
		if readOnly {
			return agent.PermissionPlan, true
		}
		if blk.Boundary.SideEffect == SideEffectExternalWrite {
			return agent.PermissionAsk, false
		}
		return agent.PermissionEdit, false
	case agent.PermissionAsk:
		if readOnly {
			return agent.PermissionPlan, true
		}
		return agent.PermissionAsk, false
	case agent.PermissionPlan:
		return agent.PermissionPlan, true
	default:
		if blk.Boundary.PermissionCeiling != "" {
			return blk.Boundary.PermissionCeiling, readOnly
		}
		return agent.PermissionPlan, readOnly
	}
}

func resolveMountedSkills(blockSkills, extraSkills []string, byName map[string]agent.Skill) []agent.Skill {
	var out []agent.Skill
	seen := map[string]bool{}
	add := func(name string) {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		if sk, ok := byName[key]; ok {
			out = append(out, sk)
		} else {
			out = append(out, agent.Skill{Name: strings.TrimSpace(name)})
		}
	}
	for _, s := range blockSkills {
		add(s)
	}
	for _, s := range extraSkills {
		add(s)
	}
	return out
}

// RenderLiveNodePrompt re-projects the latest TaskDossier state at node
// dispatch time so downstream blocks automatically receive fresh facts and
// versioned artifacts produced by upstream blocks instead of stale snapshots.
func RenderLiveNodePrompt(
	reg *Registry,
	dStore *dossier.Store,
	dossierID string,
	node config.WorkflowNode,
	upstream string,
	pinnedMem []config.MemoryEntry,
	availSkills []agent.Skill,
) (string, bool) {
	if dStore == nil || strings.TrimSpace(dossierID) == "" || strings.TrimSpace(node.BlockID) == "" {
		return "", false
	}
	if reg == nil {
		reg = NewRegistry()
	}
	blk, ok := reg.Get(node.BlockID)
	if !ok || blk.Executor.Kind != ExecutorAgent {
		return "", false
	}
	d, found, err := dStore.Get(dossierID)
	if err != nil || !found {
		return "", false
	}
	skillByName := make(map[string]agent.Skill, len(availSkills))
	for _, sk := range availSkills {
		skillByName[strings.ToLower(strings.TrimSpace(sk.Name))] = sk
	}
	goal := strings.TrimSpace(node.BlockGoal)
	if goal == "" {
		goal = blk.Description
	}
	mounted := resolveMountedSkills(blk.Executor.Skills, node.ExtraSkills, skillByName)
	projected := dossier.ProjectContext(d, blk.Contract, dossier.ProjectOptions{
		StepGoal:       goal,
		BlockGuidance:  blk.Executor.SystemGuidance,
		MountedSkills:  mounted,
		PinnedMemories: pinnedMem,
		ReadArtifact: func(did, aid string) (string, error) {
			body, _, err := dStore.ReadArtifact(did, aid)
			return body, err
		},
		ReadSourceRaw: dStore.ReadSourceRaw,
	})
	// Always include a concise immediate upstream excerpt when non-empty so
	// shell exit codes, verification results, or human gate notes are never
	// hidden behind previously written artifacts.
	if up := strings.TrimSpace(upstream); up != "" {
		if runes := []rune(up); len(runes) > 2000 {
			up = strings.TrimSpace(string(runes[:2000])) + "\n...(truncated)"
		}
		projected += "\n\n## Immediate Upstream Output\n" + up
	}
	return projected, true
}

// ArchiveNodeOutput ensures every completed block that declares a deliverable
// artifact (or a human gate with a note) persists its outcome back into the
// TaskDossier even if the agent did not explicitly call dossier_write_artifact.
func ArchiveNodeOutput(
	reg *Registry,
	dStore *dossier.Store,
	dossierID string,
	node config.WorkflowNode,
	output string,
	gateNote string,
) {
	if dStore == nil || strings.TrimSpace(dossierID) == "" {
		return
	}
	if node.Kind == config.NodeGate {
		if note := strings.TrimSpace(gateNote); note != "" {
			topic := strings.TrimSpace(node.Title)
			if topic == "" {
				topic = "Gate Approval"
			}
			_, _ = dStore.AddDecision(dossierID, dossier.DecisionRecord{
				Topic:     topic,
				Decision:  note,
				DecidedBy: "human",
			})
		}
		return
	}
	if strings.TrimSpace(node.BlockID) == "" || strings.TrimSpace(output) == "" {
		return
	}
	if reg == nil {
		reg = NewRegistry()
	}
	blk, ok := reg.Get(node.BlockID)
	if !ok || blk.Contract.ProducesArtifact == "" {
		return
	}
	if dStore.HasArtifactFromStep(dossierID, node.ID, blk.Contract.ProducesArtifact) {
		return
	}
	title := strings.TrimSpace(node.Title)
	if title == "" {
		title = blk.Name
	}
	_, _ = dStore.WriteArtifact(dossierID, dossier.WriteArtifactRequest{
		Kind:              blk.Contract.ProducesArtifact,
		Title:             title,
		Content:           strings.TrimSpace(output),
		ProducedByStep:    node.ID,
		SupersedePrevious: true,
	})
}
