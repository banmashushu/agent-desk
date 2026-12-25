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
	lastWriteIdx := -1
	firstDeliverIdx := -1
	firstExternalWriteIdx := -1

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
		}
		if blk.Boundary.SideEffect == SideEffectExternalWrite && firstExternalWriteIdx < 0 {
			firstExternalWriteIdx = i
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
			if lastWriteIdx >= 0 {
				verifyStep.DependsOn = []string{out.Steps[lastWriteIdx].ID}
			}
			insertAt := len(out.Steps)
			if firstDeliverIdx >= 0 && firstDeliverIdx > lastWriteIdx {
				insertAt = firstDeliverIdx
				// Make the deliver step wait on the newly inserted verification step.
				out.Steps[firstDeliverIdx].DependsOn = appendUnique(out.Steps[firstDeliverIdx].DependsOn, verifyStep.ID)
			}
			out.Steps = slices.Insert(out.Steps, insertAt, verifyStep)
			notes = append(notes, fmt.Sprintf("Auto-added verification step (`%s`) before delivery.", cmd))
			// Adjust external write index if we inserted ahead of it.
			if firstExternalWriteIdx >= insertAt {
				firstExternalWriteIdx++
			}
		} else {
			notes = append(notes, "No project test command detected; skipped auto-injecting shell verification step.")
		}
	}

	// 3. Human approval gate invariant before external writes.
	if firstExternalWriteIdx >= 0 {
		hasPrecedingGate := false
		for i := 0; i < firstExternalWriteIdx; i++ {
			st := out.Steps[i]
			if !st.Enabled || st.Status == dossier.StepSkipped {
				continue
			}
			if blk, ok := reg.Get(st.BlockID); ok && (blk.Category == CategoryGate || blk.Boundary.RequiresHumanApproval) {
				hasPrecedingGate = true
				break
			}
		}
		if !hasPrecedingGate {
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
			if firstExternalWriteIdx > 0 {
				prev := out.Steps[firstExternalWriteIdx-1].ID
				gateStep.DependsOn = []string{prev}
			}
			out.Steps[firstExternalWriteIdx].DependsOn = appendUnique(out.Steps[firstExternalWriteIdx].DependsOn, gateStep.ID)
			out.Steps = slices.Insert(out.Steps, firstExternalWriteIdx, gateStep)
			notes = append(notes, "Auto-added human approval gate before external write action.")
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

func appendUnique(in []string, val string) []string {
	if val == "" || slices.Contains(in, val) {
		return in
	}
	return append(in, val)
}
