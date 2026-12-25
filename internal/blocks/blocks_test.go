package blocks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
)

func TestDetectProjectTestCommand(t *testing.T) {
	goDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module example.com/app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cmd, ok := DetectProjectTestCommand(goDir); !ok || cmd != "go test ./..." {
		t.Fatalf("go repo: got (%q, %v)", cmd, ok)
	}

	// Default npm init placeholder must not be treated as a real test suite.
	nodePlaceholder := t.TempDir()
	if err := os.WriteFile(filepath.Join(nodePlaceholder, "package.json"), []byte(`{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if cmd, ok := DetectProjectTestCommand(nodePlaceholder); ok {
		t.Fatalf("placeholder package.json should not match, got %q", cmd)
	}

	nodeReal := t.TempDir()
	if err := os.WriteFile(filepath.Join(nodeReal, "package.json"), []byte(`{"scripts":{"test":"vitest run"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nodeReal, "pnpm-lock.yaml"), []byte("lockfileVersion: 9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cmd, ok := DetectProjectTestCommand(nodeReal); !ok || cmd != "pnpm test" {
		t.Fatalf("pnpm repo: got (%q, %v)", cmd, ok)
	}

	emptyDir := t.TempDir()
	if cmd, ok := DetectProjectTestCommand(emptyDir); ok {
		t.Fatalf("empty dir should not detect command, got %q", cmd)
	}
}

func TestPolicyEngineVerifyInjectionAndGracefulSkip(t *testing.T) {
	reg := NewRegistry()
	basePlan := dossier.ExecutionPlan{
		ID:        "plan-1",
		DossierID: "dos-1",
		Steps: []dossier.PlanStep{
			{ID: "s1", BlockID: BlockImplCode, Title: "Fix code", Goal: "Patch bug", Enabled: true, Status: dossier.StepPending},
			{ID: "s2", BlockID: BlockDeliverReply, Title: "Reply", Goal: "Draft reply", DependsOn: []string{"s1"}, Enabled: true, Status: dossier.StepPending},
		},
	}

	// Go project: Policy auto-enables worktree AND inserts verify.shell-checks before deliver.
	goDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module test\n"), 0o600)
	enforced := ApplyPolicies(basePlan, reg, PolicyContext{ProjectDir: goDir, IsGitRepo: true})
	if !enforced.Worktree {
		t.Fatalf("expected Policy to enable Worktree for local_write in git repo")
	}
	if len(enforced.Steps) != 3 {
		t.Fatalf("expected 3 steps with auto-inserted verify, got %d: %+v", len(enforced.Steps), enforced.Steps)
	}
	if enforced.Steps[1].BlockID != BlockVerifyShell || enforced.Steps[1].AddedByPolicy != PolicyVerifyBeforeDeliver {
		t.Fatalf("expected middle step to be policy verify, got %+v", enforced.Steps[1])
	}
	if enforced.Steps[1].CommandOverride != "go test ./..." {
		t.Fatalf("unexpected verify command: %q", enforced.Steps[1].CommandOverride)
	}

	// Project with no test command: gracefully skips verification without failing.
	emptyDir := t.TempDir()
	degraded := ApplyPolicies(basePlan, reg, PolicyContext{ProjectDir: emptyDir, IsGitRepo: false})
	if len(degraded.Steps) != 2 {
		t.Fatalf("expected 2 steps when no test command detected, got %d", len(degraded.Steps))
	}
	if len(degraded.PolicyNotes) == 0 {
		t.Fatalf("expected explanatory policy note for graceful degradation")
	}
}

func TestPlannerProposePlanWithFencedAIJSON(t *testing.T) {
	goDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module demo\n"), 0o600)

	reg := NewRegistry()
	p := &Planner{
		Registry: reg,
		Now:      func() time.Time { return time.Date(2026, 12, 24, 16, 0, 0, 0, time.UTC) },
		RunAI: func(_ context.Context, prompt string) (string, error) {
			if !strings.Contains(prompt, "PROJ-1428") {
				t.Errorf("planner prompt missing source context:\n%s", prompt)
			}
			return "```json\n" + `{
				"rationale": "Gather Jira context, analyze root cause, then patch.",
				"worktree": false,
				"steps": [
					{"id": "s1", "blockId": "gather.external-context", "title": "Read Jira", "goal": "Inspect PROJ-1428", "provider": "claude"},
					{"id": "s2", "blockId": "nonexistent.block", "title": "Bad", "goal": "Should be ignored"},
					{"id": "s3", "blockId": "analyze.root-cause", "title": "Trace timeout", "goal": "Find 504 cause", "dependsOn": ["s1"]},
					{"id": "s4", "blockId": "impl.code-change", "title": "Fix timeout", "goal": "Patch query", "provider": "codex", "dependsOn": ["s3"], "extraSkills": ["sql-tuning"]}
				]
			}` + "\n```", nil
		},
	}

	d := dossier.TaskDossier{
		ID: "dos-1428",
		Facts: dossier.WorkingFacts{
			Goal:     "Fix 504 timeout on export",
			TaskKind: dossier.TaskBugfix,
		},
		Sources: []dossier.SourceRef{
			{ID: "src-1", Platform: todos.PlatformJira, URI: "https://jira/PROJ-1428", Summary: "Export times out"},
		},
	}

	plan, err := p.ProposePlan(context.Background(), ProposeRequest{
		Dossier:            d,
		AvailableProviders: []agent.Provider{agent.Claude, agent.Codex},
		Policy:             PolicyContext{ProjectDir: goDir, IsGitRepo: true},
	})
	if err != nil {
		t.Fatalf("ProposePlan: %v", err)
	}
	if plan.PlannerSource != "ai" {
		t.Fatalf("expected ai planner source, got %q", plan.PlannerSource)
	}
	if !plan.Worktree {
		t.Fatalf("expected PolicyEngine to force worktree=true")
	}
	// 3 valid AI steps + 1 auto-injected policy verify step = 4.
	if len(plan.Steps) != 4 {
		t.Fatalf("expected 4 steps (invalid block filtered, verify injected), got %d: %+v", len(plan.Steps), plan.Steps)
	}
	if plan.Steps[3].BlockID != BlockVerifyShell {
		t.Fatalf("expected last step to be auto-injected verify, got %+v", plan.Steps[3])
	}

	// Compile into a validated WorkflowGraph, skipping step 0 to test dependency relinking.
	plan.Steps[0].Enabled = false
	graph, err := CompileToWorkflowGraph(CompileOptions{
		Dossier:            d,
		Plan:               plan,
		Registry:           reg,
		AvailableProviders: []agent.Provider{agent.Claude, agent.Codex},
		AvailableSkills: []agent.Skill{
			{Name: "sql-tuning", Description: "SQL indexing tips", Path: "/skills/sql-tuning/SKILL.md"},
		},
	})
	if err != nil {
		t.Fatalf("CompileToWorkflowGraph: %v", err)
	}
	// 1 input node + 3 enabled steps = 4 nodes.
	if len(graph.Nodes) != 4 {
		t.Fatalf("expected 4 workflow nodes, got %d", len(graph.Nodes))
	}
	foundSkill := false
	for _, n := range graph.Nodes {
		if n.Kind == config.NodeAgent && strings.Contains(n.Prompt, "sql-tuning") {
			foundSkill = true
		}
	}
	if !foundSkill {
		t.Fatalf("expected mounted skill injected into compiled node prompt")
	}
}

func TestCompileToWorkflowGraphPermissionsAndOrthogonalPlanMode(t *testing.T) {
	reg := NewRegistry()
	d := dossier.TaskDossier{
		ID:    "dos_perm",
		Facts: dossier.WorkingFacts{Goal: "Fix timeout and report back"},
	}
	baseSteps := []dossier.PlanStep{
		{ID: "s1", BlockID: BlockAnalyzeRoot, Title: "Analyze", Enabled: true},
		{ID: "s2", BlockID: BlockImplCode, Title: "Implement", DependsOn: []string{"s1"}, Enabled: true},
		{ID: "s3", BlockID: BlockDeliverSyncExt, Title: "Sync Jira", DependsOn: []string{"s2"}, Enabled: true},
	}

	// Default (unset Permission) leaves node.Permission empty so workflow.Engine
	// inherits each provider's Settings permission, with orthogonal PlanMode on read-only blocks.
	settingsGraph, err := CompileToWorkflowGraph(CompileOptions{
		Dossier:            d,
		Plan:               dossier.ExecutionPlan{ID: "p-settings", Steps: baseSteps},
		Registry:           reg,
		AvailableProviders: []agent.Provider{agent.Claude, agent.Codex},
	})
	if err != nil {
		t.Fatalf("CompileToWorkflowGraph settings-default: %v", err)
	}
	byID := map[string]config.WorkflowNode{}
	for _, n := range settingsGraph.Nodes {
		byID[n.ID] = n
	}
	if byID["s1"].Permission != "" || !byID["s1"].PlanMode {
		t.Fatalf("read-only step in default mode = (%q, planMode=%v), want (\"\", true)", byID["s1"].Permission, byID["s1"].PlanMode)
	}
	if byID["s2"].Permission != "" || byID["s2"].PlanMode {
		t.Fatalf("impl step in default mode = (%q, planMode=%v), want (\"\", false)", byID["s2"].Permission, byID["s2"].PlanMode)
	}
	if byID["s3"].Permission != "" || byID["s3"].PlanMode {
		t.Fatalf("sync step in default mode = (%q, planMode=%v), want (\"\", false)", byID["s3"].Permission, byID["s3"].PlanMode)
	}

	// Explicit Auto mode compiles to PermissionAuto with orthogonal PlanMode on read-only blocks.
	autoGraph, err := CompileToWorkflowGraph(CompileOptions{
		Dossier:            d,
		Plan:               dossier.ExecutionPlan{ID: "p-auto", Permission: agent.PermissionAuto, Steps: baseSteps},
		Registry:           reg,
		AvailableProviders: []agent.Provider{agent.Claude, agent.Codex},
	})
	if err != nil {
		t.Fatalf("CompileToWorkflowGraph auto: %v", err)
	}
	byID = map[string]config.WorkflowNode{}
	for _, n := range autoGraph.Nodes {
		byID[n.ID] = n
	}
	if byID["s1"].Permission != string(agent.PermissionAuto) || !byID["s1"].PlanMode {
		t.Fatalf("read-only step in auto mode = (%q, planMode=%v), want (auto, true)", byID["s1"].Permission, byID["s1"].PlanMode)
	}
	if byID["s2"].Permission != string(agent.PermissionAuto) || byID["s2"].PlanMode {
		t.Fatalf("impl step in auto mode = (%q, planMode=%v), want (auto, false)", byID["s2"].Permission, byID["s2"].PlanMode)
	}
	if byID["s3"].Permission != string(agent.PermissionAuto) || byID["s3"].PlanMode {
		t.Fatalf("sync step in auto mode = (%q, planMode=%v), want (auto, false)", byID["s3"].Permission, byID["s3"].PlanMode)
	}

	// Explicit Edit mode restores read-only=plan, impl=edit, external=ask.
	editGraph, err := CompileToWorkflowGraph(CompileOptions{
		Dossier:            d,
		Plan:               dossier.ExecutionPlan{ID: "p-edit", Permission: agent.PermissionEdit, Steps: baseSteps},
		Registry:           reg,
		AvailableProviders: []agent.Provider{agent.Claude, agent.Codex},
	})
	if err != nil {
		t.Fatalf("CompileToWorkflowGraph edit: %v", err)
	}
	byID = map[string]config.WorkflowNode{}
	for _, n := range editGraph.Nodes {
		byID[n.ID] = n
	}
	if byID["s1"].Permission != string(agent.PermissionPlan) || !byID["s1"].PlanMode {
		t.Fatalf("read-only step in edit mode = (%q, planMode=%v), want (plan, true)", byID["s1"].Permission, byID["s1"].PlanMode)
	}
	if byID["s2"].Permission != string(agent.PermissionEdit) || byID["s2"].PlanMode {
		t.Fatalf("impl step in edit mode = (%q, planMode=%v), want (edit, false)", byID["s2"].Permission, byID["s2"].PlanMode)
	}
	if byID["s3"].Permission != string(agent.PermissionAsk) || byID["s3"].PlanMode {
		t.Fatalf("sync step in edit mode = (%q, planMode=%v), want (ask, false)", byID["s3"].Permission, byID["s3"].PlanMode)
	}
}
