package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"agent-desk/internal/config"
	"agent-desk/internal/proc"
)

const suggestTimeout = 12 * time.Second

// newPromptSuggester returns a fast, side-effect-free one-shot predictor for
// composer ghost-text follow-up suggestions using the fastest available local
// CLI (Claude Haiku with --no-session-persistence --tools "", else Antigravity).
func newPromptSuggester(tools config.Tools, env []string) func(ctx context.Context, prompt string) (string, error) {
	claudePath := strings.TrimSpace(tools.Claude)
	agyPath := strings.TrimSpace(tools.Antigravity)
	if claudePath == "" && agyPath == "" {
		return nil
	}
	return func(parent context.Context, prompt string) (string, error) {
		ctx, cancel := context.WithTimeout(parent, suggestTimeout)
		defer cancel()

		var spec proc.Spec
		if claudePath != "" {
			spec = proc.Spec{
				Path: claudePath,
				Args: []string{
					"-p",
					"--model", "haiku",
					"--effort", "low",
					"--no-session-persistence",
					"--tools", "",
					"--output-format", "text",
					prompt,
				},
				Env: env,
			}
		} else {
			spec = proc.Spec{
				Path: agyPath,
				Args: []string{
					"-p",
					"--effort", "low",
					"--disable-slash-commands",
					"--output-format", "text",
					prompt,
				},
				Env: env,
			}
		}
		out, err := proc.Output(ctx, spec)
		if err != nil {
			return "", fmt.Errorf("suggest: %w", err)
		}
		return string(out), nil
	}
}
