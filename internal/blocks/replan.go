package blocks

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/dossier"
)

// MaxReplansPerRun bounds how many mid-flight plan pivots can be applied to
// one task execution, preventing runaway replan loops.
const MaxReplansPerRun = 3

var (
	// ErrReplanLimitReached is returned when a plan already hit MaxReplansPerRun.
	ErrReplanLimitReached = errors.New("blocks: maximum mid-flight replans reached for this run")
	// ErrInvalidReplanAction is returned for unsupported ReplanDecision.Action values.
	ErrInvalidReplanAction = errors.New("blocks: unsupported replan action")
)

// ValidateReplanDecision checks dec against plan and reg without mutating plan.
func ValidateReplanDecision(plan dossier.ExecutionPlan, dec dossier.ReplanDecision, reg *Registry) error {
	if plan.ReplanCount >= MaxReplansPerRun {
		return ErrReplanLimitReached
	}
	if reg == nil {
		reg = NewRegistry()
	}
	switch strings.TrimSpace(dec.Action) {
	case "continue":
		return nil
	case "pause_for_human":
		if strings.TrimSpace(dec.Reason) == "" && len(dec.Questions) == 0 {
			return errors.New("blocks: pause_for_human requires a reason or at least one question")
		}
		return nil
	case "insert_steps":
		if len(dec.NewSteps) == 0 {
			return errors.New("blocks: insert_steps requires at least one new step")
		}
	case "replace_remaining":
		// Allowing empty NewSteps means "skip all remaining pending steps and finish".
	default:
		return fmt.Errorf("%w: %q", ErrInvalidReplanAction, dec.Action)
	}
	for _, st := range dec.NewSteps {
		if _, ok := reg.Get(st.BlockID); !ok {
			return fmt.Errorf("blocks: replan references unknown block %q", st.BlockID)
		}
	}
	return nil
}

// ApplyReplan applies a validated mid-flight ReplanDecision to plan, preserving
// completed/running steps, skipping or splicing pending downstream steps, and
// re-running PolicyEngine so bottom-line guardrails can never be bypassed.
func ApplyReplan(
	plan dossier.ExecutionPlan,
	dec dossier.ReplanDecision,
	reg *Registry,
	pctx PolicyContext,
	now time.Time,
) (dossier.ExecutionPlan, error) {
	if reg == nil {
		reg = NewRegistry()
	}
	if err := ValidateReplanDecision(plan, dec, reg); err != nil {
		return dossier.ExecutionPlan{}, err
	}
	if now.IsZero() {
		now = time.Now()
	}

	out := plan.Clone()
	dec.Action = strings.TrimSpace(dec.Action)
	dec.Reason = strings.TrimSpace(dec.Reason)
	dec.InsertAfter = strings.TrimSpace(dec.InsertAfter)
	if dec.At.IsZero() {
		dec.At = now
	}

	afterIdx := -1
	if dec.InsertAfter != "" {
		afterIdx = slices.IndexFunc(out.Steps, func(s dossier.PlanStep) bool { return s.ID == dec.InsertAfter })
	}
	if afterIdx < 0 {
		// Default anchor: the last non-pending (done/running) step.
		for i := len(out.Steps) - 1; i >= 0; i-- {
			if out.Steps[i].Status == dossier.StepDone || out.Steps[i].Status == dossier.StepRunning {
				afterIdx = i
				dec.InsertAfter = out.Steps[i].ID
				break
			}
		}
	}

	normalizeNewSteps := func(raw []dossier.PlanStep, anchorID string) []dossier.PlanStep {
		built := make([]dossier.PlanStep, 0, len(raw))
		prevID := anchorID
		for i, st := range raw {
			blk, _ := reg.Get(st.BlockID)
			id := strings.TrimSpace(st.ID)
			if id == "" || hasStepID(out.Steps, id) || hasStepID(built, id) {
				id = uniqueStepID(append(slices.Clone(out.Steps), built...), fmt.Sprintf("rp%d-s%d", out.Revision+1, i+1))
			}
			title := strings.TrimSpace(st.Title)
			if title == "" {
				title = blk.Name
			}
			goal := strings.TrimSpace(st.Goal)
			if goal == "" {
				goal = blk.Description
			}
			deps := slices.Clone(st.DependsOn)
			if len(deps) == 0 && prevID != "" {
				deps = []string{prevID}
			}
			ns := dossier.PlanStep{
				ID:               id,
				BlockID:          blk.ID,
				Title:            title,
				Goal:             goal,
				ProviderOverride: st.ProviderOverride,
				ModelOverride:    st.ModelOverride,
				CommandOverride:  st.CommandOverride,
				DependsOn:        deps,
				ExtraSkills:      slices.Clone(st.ExtraSkills),
				Enabled:          true,
				Status:           dossier.StepPending,
			}
			built = append(built, ns)
			prevID = id
		}
		return built
	}

	switch dec.Action {
	case "continue":
		out.PendingReplan = nil
		out.UpdatedAt = now
		return out, nil

	case "pause_for_human":
		out.PendingReplan = nil
		out.Revision++
		out.ReplanCount++
		out.ReplanHistory = append(out.ReplanHistory, dec)
		out.UpdatedAt = now
		return out, nil

	case "replace_remaining":
		// Mark all pending steps after afterIdx as skipped.
		for i := afterIdx + 1; i < len(out.Steps); i++ {
			if out.Steps[i].Status == dossier.StepPending || out.Steps[i].Status == "" {
				out.Steps[i].Enabled = false
				out.Steps[i].Status = dossier.StepSkipped
				out.Steps[i].SkipReason = dec.Reason
			}
		}
		if len(dec.NewSteps) > 0 {
			inserted := normalizeNewSteps(dec.NewSteps, dec.InsertAfter)
			out.Steps = append(out.Steps, inserted...)
		}

	case "insert_steps":
		inserted := normalizeNewSteps(dec.NewSteps, dec.InsertAfter)
		insertPos := afterIdx + 1
		if insertPos < 0 {
			insertPos = 0
		}
		if insertPos > len(out.Steps) {
			insertPos = len(out.Steps)
		}
		// Re-link any immediate downstream pending step that depended on dec.InsertAfter
		// to depend on the tail of the inserted steps instead.
		if len(inserted) > 0 && dec.InsertAfter != "" {
			tailID := inserted[len(inserted)-1].ID
			for i := insertPos; i < len(out.Steps); i++ {
				if out.Steps[i].Status != dossier.StepPending && out.Steps[i].Status != "" {
					continue
				}
				for j, dep := range out.Steps[i].DependsOn {
					if dep == dec.InsertAfter {
						out.Steps[i].DependsOn[j] = tailID
					}
				}
			}
		}
		out.Steps = slices.Insert(out.Steps, insertPos, inserted...)
	}

	out.PendingReplan = nil
	out.Revision++
	out.ReplanCount++
	out.ReplanHistory = append(out.ReplanHistory, dec)
	out.UpdatedAt = now

	// Re-enforce Policy invariants on the pivoted plan so verification and
	// external-write human gates can never be bypassed by a replan.
	out = ApplyPolicies(out, reg, pctx)
	return out, nil
}

func hasStepID(steps []dossier.PlanStep, id string) bool {
	for _, s := range steps {
		if s.ID == id {
			return true
		}
	}
	return false
}
