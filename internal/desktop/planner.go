package desktop

import (
	"context"
	"fmt"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/config"
	"agent-desk/internal/proc"
)

const plannerPromptTimeout = 45 * time.Second

// runPlannerPrompt executes the Dynamic Task Planner prompt using the user's
// explicitly configured PlannerProvider / PlannerModel when set, falling back
// to runLightweightAIPrompt when unset or unavailable.
func runPlannerPrompt(ctx context.Context, settings config.Settings, env []string, prompt string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, plannerPromptTimeout)
	defer cancel()

	prov := settings.PlannerProvider
	model := strings.TrimSpace(settings.PlannerModel)

	switch prov {
	case agent.Claude:
		if bin := strings.TrimSpace(settings.Tools.Claude); bin != "" {
			args := []string{"-p", "--no-session-persistence", "--output-format", "text", "--permission-mode", "plan"}
			if model != "" {
				args = append(args, "--model", model)
			}
			args = append(args, prompt)
			out, err := proc.Output(runCtx, proc.Spec{Path: bin, Args: args, Env: env})
			if err == nil && strings.TrimSpace(string(out)) != "" {
				return string(out), nil
			}
			if model != "" {
				// Retry without explicit model alias if custom relay rejects it.
				out, err = proc.Output(runCtx, proc.Spec{
					Path: bin,
					Args: []string{"-p", "--no-session-persistence", "--output-format", "text", "--permission-mode", "plan", prompt},
					Env:  env,
				})
				if err == nil && strings.TrimSpace(string(out)) != "" {
					return string(out), nil
				}
			}
		}
	case agent.Codex:
		if bin := strings.TrimSpace(settings.Tools.Codex); bin != "" {
			args := []string{"exec", "--skip-git-repo-check", "-c", `model_reasoning_effort="low"`}
			if model != "" {
				args = append(args, "-m", model)
			}
			args = append(args, prompt)
			out, err := proc.Output(runCtx, proc.Spec{Path: bin, Args: args, Env: env})
			if err == nil && strings.TrimSpace(string(out)) != "" {
				return string(out), nil
			}
		}
	case agent.Antigravity:
		if bin := strings.TrimSpace(settings.Tools.Antigravity); bin != "" {
			args := []string{"-p", prompt}
			if model != "" {
				args = append(args, "--model", model)
			}
			out, err := proc.Output(runCtx, proc.Spec{Path: bin, Args: args, Env: env})
			if err == nil && strings.TrimSpace(string(out)) != "" {
				return string(out), nil
			}
		}
	case "":
		// Auto-route via lightweight helper; honor PlannerModel on Claude if specified.
		if model != "" {
			if bin := strings.TrimSpace(settings.Tools.Claude); bin != "" {
				out, err := proc.Output(runCtx, proc.Spec{
					Path: bin,
					Args: []string{"-p", "--no-session-persistence", "--model", model, "--output-format", "text", "--permission-mode", "plan", prompt},
					Env:  env,
				})
				if err == nil && strings.TrimSpace(string(out)) != "" {
					return string(out), nil
				}
			}
		}
	}

	out, err := runLightweightAIPrompt(runCtx, settings.Tools, env, prompt)
	if err != nil {
		return "", fmt.Errorf("planner: %w", err)
	}
	return out, nil
}

// newSmartPlanner builds a blocks.Planner backed by the user's live settings
// and persistent CapabilityBlock/Playbook catalog.
func newSmartPlanner(settings *config.Store, catalog *blocks.CatalogStore, env []string) *blocks.Planner {
	return &blocks.Planner{
		Catalog: catalog,
		RunAI: func(ctx context.Context, prompt string) (string, error) {
			var cur config.Settings
			if settings != nil {
				cur = settings.Get()
			}
			return runPlannerPrompt(ctx, cur, env, prompt)
		},
	}
}
