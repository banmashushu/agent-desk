package desktop

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/proc"
	"agent-desk/internal/view"
)

const suggestTimeout = 60 * time.Second

// newPromptPredictors returns the composer's ghost-text predictors, keyed by
// provider. A session's conversation may only reach the agent it already
// uses, so each provider predicts with its own CLI, and a provider without a
// one-shot predictor gets none rather than borrowing another provider's.
func newPromptPredictors(tools config.Tools, env []string) map[agent.Provider]view.Predictor {
	preds := map[agent.Provider]view.Predictor{}
	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		if spec, ok := predictorSpec(p, tools); ok {
			spec.Env = env
			preds[p] = oneShotPredictor(p, spec)
		}
	}
	return preds
}

// predictorSpec returns the fast, side-effect-free one-shot command that
// predicts with provider p's own CLI, without the prompt; false when p has
// none.
func predictorSpec(p agent.Provider, tools config.Tools) (proc.Spec, bool) {
	switch p {
	case agent.Claude:
		path := strings.TrimSpace(tools.Claude)
		return proc.Spec{Path: path, Args: []string{
			"-p",
			"--model", "haiku",
			"--effort", "low",
			"--no-session-persistence",
			"--tools", "",
			"--output-format", "text",
		}}, path != ""
	case agent.Codex:
		path := strings.TrimSpace(tools.Codex)
		return proc.Spec{Path: path, Args: []string{
			"exec",
			"--ephemeral",
			"--sandbox", "read-only",
			"--skip-git-repo-check",
			"--ignore-rules",
			"--color", "never",
			"-c", `model_reasoning_effort="low"`,
		}}, path != ""
	case agent.Antigravity:
		path := strings.TrimSpace(tools.Antigravity)
		// agy requires -p to immediately precede the prompt argument.
		return proc.Spec{Path: path, Args: []string{
			"--effort", "low",
			"--disable-slash-commands",
			"--output-format", "text",
			"-p",
		}}, path != ""
	default:
		return proc.Spec{}, false
	}
}

// oneShotPredictor runs base with the prompt as its last argument and
// returns what it printed.
func oneShotPredictor(p agent.Provider, base proc.Spec) view.Predictor {
	return func(parent context.Context, prompt string, env []string) (string, error) {
		ctx, cancel := context.WithTimeout(parent, suggestTimeout)
		defer cancel()
		spec := base
		// Clip, so concurrent calls never share the appended slot.
		spec.Args = append(slices.Clip(base.Args), prompt)
		if len(env) > 0 && providerUsesSessionEnv(p) {
			// The session's project environment goes on top only for providers
			// whose session driver runs with per-session Env (e.g. Claude).
			// Shared-process providers like Antigravity run sessions with the
			// app's base environment, so predictions must follow that same route.
			spec.Env = append(slices.Clip(base.Env), env...)
		}
		out, err := proc.Output(ctx, spec)
		if err != nil {
			return "", fmt.Errorf("suggest with %s: %w", p, err)
		}
		return string(out), nil
	}
}

func providerUsesSessionEnv(p agent.Provider) bool {
	return p == agent.Claude
}
