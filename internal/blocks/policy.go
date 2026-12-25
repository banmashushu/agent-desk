package blocks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agent-desk/internal/dossier"
)

const (
	PolicyWorktreeOnWrite    = "policy.worktree-on-write"
	PolicyVerifyBeforeDeliver = "policy.verify-before-deliver"
	PolicyGateExternalWrite  = "policy.gate-external-write"
)

// PolicyContext supplies project-level facts needed to enforce deterministic
// invariants on a dynamic ExecutionPlan.
type PolicyContext struct {
	ProjectDir      string
	IsGitRepo       bool
	CustomVerifyCmd string // optional explicit test/check command override
}

// ApplyPolicies deterministically validates and augments plan with project
// invariants:
//  1. Local code writes inside a git repo require worktree isolation.
//  2. Local code writes require an automated verification block before delivery
//     when a project test command is configured or detected; projects without a
//     detectable test command gracefully skip auto-injection with an explicit note.
//  3. External writes require a preceding human approval gate.
func ApplyPolicies(plan dossier.ExecutionPlan, reg *Registry, pctx PolicyContext) dossier.ExecutionPlan {
	out := plan.Clone()
	if reg == nil {
		reg = NewRegistry()
	}

	var notes []string
	hasLocalWrite := false
	hasVerify := false
	var localWriteIDs []string
	lastWriteIdx := -1
	firstDeliverIdx := -1

	for i, st := range out.Steps {
		if !st.Enabled || st.Status == dossier.StepSkipped {
			continue
		}
		blk, ok := reg.Get(st.BlockID)
		if !ok {
			continue
		}
		if blk.Boundary.SideEffect == SideEffectLocalWrite {
			hasLocalWrite = true
			lastWriteIdx = i
			localWriteIDs = append(localWriteIDs, st.ID)
		}
		if blk.Category == CategoryVerify {
			hasVerify = true
		}
		if blk.Category == CategoryDeliver && firstDeliverIdx < 0 {
			firstDeliverIdx = i
		}
	}

	// 1. Worktree isolation invariant for local code edits in a git repo.
	if hasLocalWrite && pctx.IsGitRepo && !out.Worktree {
		out.Worktree = true
		notes = append(notes, "Enabled isolated git worktree automatically because this plan modifies local code.")
	}

	// 2. Automated verification invariant (with graceful degradation when no test command exists).
	if hasLocalWrite && !hasVerify {
		cmd := strings.TrimSpace(pctx.CustomVerifyCmd)
		if cmd == "" {
			cmd, _ = DetectProjectTestCommand(pctx.ProjectDir)
		}
		if cmd != "" {
			verifyStep := dossier.PlanStep{
				ID:              uniqueStepID(out.Steps, "policy-verify"),
				BlockID:         BlockVerifyShell,
				Title:           "Automated Checks & Tests",
				Goal:            fmt.Sprintf("Verify changes with `%s`", cmd),
				CommandOverride: cmd,
				AddedByPolicy:   PolicyVerifyBeforeDeliver,
				PolicyNote:      "Auto-added by policy: verify code changes before delivery",
				Enabled:         true,
				Status:          dossier.StepPending,
			}
			if len(localWriteIDs) > 0 {
				verifyStep.DependsOn = slices.Clone(localWriteIDs)
			}
			insertAt := len(out.Steps)
			if firstDeliverIdx >= 0 && firstDeliverIdx > lastWriteIdx {
				insertAt = firstDeliverIdx
				// Re-route deliver steps after lastWriteIdx to depend on verifyStep
				// rather than bypassing verification via direct write edges.
				for j := firstDeliverIdx; j < len(out.Steps); j++ {
					st := &out.Steps[j]
					if !st.Enabled || st.Status == dossier.StepSkipped {
						continue
					}
					blk, ok := reg.Get(st.BlockID)
					if !ok || blk.Category != CategoryDeliver {
						continue
					}
					// Replace direct deps on localWriteIDs with verifyStep.ID.
					filtered := make([]string, 0, len(st.DependsOn)+1)
					for _, dep := range st.DependsOn {
						if !slices.Contains(localWriteIDs, dep) {
							filtered = append(filtered, dep)
						}
					}
					st.DependsOn = appendUnique(filtered, verifyStep.ID)
				}
			}
			out.Steps = slices.Insert(out.Steps, insertAt, verifyStep)
			notes = append(notes, fmt.Sprintf("Auto-added verification step (`%s`) before delivery.", cmd))
		} else {
			notes = append(notes, "No project test command detected; skipped auto-injecting shell verification step.")
		}
	}

	// 3. Human approval gate invariant before EVERY external write step.
	// Verify via transitive DependsOn edges (not merely list position) so
	// parallel branches can never execute an external write before an approval
	// gate actually completes.
	addedGateNote := false
	for i := 0; i < len(out.Steps); i++ {
		st := out.Steps[i]
		if !st.Enabled || st.Status == dossier.StepSkipped {
			continue
		}
		blk, ok := reg.Get(st.BlockID)
		if !ok || blk.Boundary.SideEffect != SideEffectExternalWrite {
			continue
		}
		anc := enabledStepAncestors(out.Steps, st.ID)
		hasGateAnc := false
		for _, cand := range out.Steps {
			if !cand.Enabled || cand.Status == dossier.StepSkipped || !anc[cand.ID] {
				continue
			}
			if cb, ok := reg.Get(cand.BlockID); ok && (cb.Category == CategoryGate || cb.Boundary.RequiresHumanApproval) {
				hasGateAnc = true
				break
			}
		}
		if hasGateAnc {
			continue
		}

		// Try wiring to an existing preceding enabled gate that does not depend
		// on st (avoiding cycles) so parallel gate + sync steps sharing the same
		// upstream draft become strictly ordered gate -> sync.
		var wireGateID string
		for j := i - 1; j >= 0; j-- {
			cand := out.Steps[j]
			if !cand.Enabled || cand.Status == dossier.StepSkipped {
				continue
			}
			cb, ok := reg.Get(cand.BlockID)
			if !ok || (cb.Category != CategoryGate && !cb.Boundary.RequiresHumanApproval) {
				continue
			}
			gateAnc := enabledStepAncestors(out.Steps, cand.ID)
			if gateAnc[st.ID] {
				continue // wiring cand -> st would form a cycle
			}
			wireGateID = cand.ID
			break
		}
		if wireGateID != "" {
			gateAnc := enabledStepAncestors(out.Steps, wireGateID)
			filtered := make([]string, 0, len(out.Steps[i].DependsOn)+1)
			for _, dep := range out.Steps[i].DependsOn {
				if !gateAnc[dep] {
					filtered = append(filtered, dep)
				}
			}
			out.Steps[i].DependsOn = appendUnique(filtered, wireGateID)
			if !addedGateNote {
				notes = append(notes, "Enforced human approval gate dependency before external write action.")
				addedGateNote = true
			}
			continue
		}

		// No suitable existing gate: insert a dedicated policy gate right before st.
		gateStep := dossier.PlanStep{
			ID:            uniqueStepID(out.Steps, "policy-gate"),
			BlockID:       BlockGateConfirm,
			Title:         "Approve External Action",
			Goal:          "Review deliverables before writing to external platforms",
			AddedByPolicy: PolicyGateExternalWrite,
			PolicyNote:    "Auto-added by policy: human confirmation required before external writes",
			Enabled:       true,
			Status:        dossier.StepPending,
		}
		if len(out.Steps[i].DependsOn) > 0 {
			gateStep.DependsOn = slices.Clone(out.Steps[i].DependsOn)
		} else {
			for j := i - 1; j >= 0; j-- {
				if out.Steps[j].Enabled && out.Steps[j].Status != dossier.StepSkipped {
					gateStep.DependsOn = []string{out.Steps[j].ID}
					break
				}
			}
		}
		out.Steps[i].DependsOn = []string{gateStep.ID}
		out.Steps = slices.Insert(out.Steps, i, gateStep)
		i++ // advance past the inserted gate
		if !addedGateNote {
			notes = append(notes, "Auto-added human approval gate before external write action.")
			addedGateNote = true
		}
	}

	// Ensure existing VerifyShell steps have a resolved command if none was set.
	for i := range out.Steps {
		if out.Steps[i].BlockID != BlockVerifyShell || !out.Steps[i].Enabled {
			continue
		}
		if strings.TrimSpace(out.Steps[i].CommandOverride) != "" {
			continue
		}
		cmd := strings.TrimSpace(pctx.CustomVerifyCmd)
		if cmd == "" {
			cmd, _ = DetectProjectTestCommand(pctx.ProjectDir)
		}
		if cmd != "" {
			out.Steps[i].CommandOverride = cmd
		} else {
			out.Steps[i].Enabled = false
			out.Steps[i].Status = dossier.StepSkipped
			out.Steps[i].SkipReason = "No test command detected in project"
			notes = append(notes, "Disabled shell verification step because no project test command was detected.")
		}
	}

	out.PolicyNotes = notes
	return out
}

// DetectProjectTestCommand inspects projectDir for standard build/test manifests
// and returns a safe default test command, or ("", false) when none is found.
func DetectProjectTestCommand(projectDir string) (string, bool) {
	dir := strings.TrimSpace(projectDir)
	if dir == "" {
		return "", false
	}
	if fileExists(filepath.Join(dir, "go.mod")) {
		return "go test ./...", true
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(raw, &pkg) == nil {
			if t := strings.TrimSpace(pkg.Scripts["test"]); t != "" && !strings.Contains(strings.ToLower(t), "no test specified") {
				if fileExists(filepath.Join(dir, "pnpm-lock.yaml")) {
					return "pnpm test", true
				}
				if fileExists(filepath.Join(dir, "yarn.lock")) {
					return "yarn test", true
				}
				return "npm test", true
			}
		}
	}
	if fileExists(filepath.Join(dir, "Cargo.toml")) {
		return "cargo test", true
	}
	if fileExists(filepath.Join(dir, "pyproject.toml")) || fileExists(filepath.Join(dir, "pytest.ini")) {
		return "pytest", true
	}
	return "", false
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func uniqueStepID(steps []dossier.PlanStep, base string) string {
	used := make(map[string]bool, len(steps))
	for _, st := range steps {
		used[st.ID] = true
	}
	if !used[base] {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !used[cand] {
			return cand
		}
	}
}

func enabledStepAncestors(steps []dossier.PlanStep, targetID string) map[string]bool {
	deps := make(map[string][]string, len(steps))
	enabled := make(map[string]bool, len(steps))
	for _, st := range steps {
		if st.Enabled && st.Status != dossier.StepSkipped {
			enabled[st.ID] = true
			deps[st.ID] = st.DependsOn
		}
	}
	visited := map[string]bool{}
	var stack []string
	for _, d := range deps[targetID] {
		if enabled[d] {
			stack = append(stack, d)
		}
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		for _, p := range deps[cur] {
			if enabled[p] && !visited[p] {
				stack = append(stack, p)
			}
		}
	}
	return visited
}

func appendUnique(in []string, val string) []string {
	if val == "" || slices.Contains(in, val) {
		return in
	}
	return append(in, val)
}
