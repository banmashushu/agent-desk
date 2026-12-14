package claude

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"agent-desk/internal/agent"
)

// efforts are the efforts Claude Code knows; liveEfforts those it accepts
// while running via apply_flag_settings (older CLIs that reject a level fall
// back to agent.ErrNeedsRestart in setEffort).
var (
	efforts     = []string{"low", "medium", "high", "xhigh", "max"}
	liveEfforts = []string{"low", "medium", "high", "xhigh", "max"}
)

// effortOf is e when Claude Code knows it, "" otherwise: the default.
func effortOf(e string) string {
	if slices.Contains(efforts, e) {
		return e
	}
	return ""
}

// setEffort switches Claude Code's effort while it runs, where it can.
func (s *session) setEffort(ctx context.Context, effort string) error {
	s.mu.Lock()
	same := effort == s.effort
	s.mu.Unlock()
	if same {
		return nil
	}
	if effort != "" && !slices.Contains(liveEfforts, effort) {
		return agent.ErrNeedsRestart
	}
	var level any = effort
	if effort == "" {
		level = nil // back to Claude Code's own
	}
	err := s.conn.Control(ctx, map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": level}}, nil)
	switch {
	case errors.Is(err, ErrClosed):
		return fmt.Errorf("claude: set effort: %w", agent.ErrClosed)
	case err != nil:
		// Taken at the next start instead.
		return fmt.Errorf("%w: %v", agent.ErrNeedsRestart, err)
	}
	s.mu.Lock()
	s.effort = effort
	s.mu.Unlock()
	return nil
}

// wireModel is a model as Claude Code offers it.
type wireModel struct {
	Value          string   `json:"value"`
	DisplayName    string   `json:"displayName"`
	ResolvedModel  string   `json:"resolvedModel"`
	SupportsEffort bool     `json:"supportsEffort"`
	EffortLevels   []string `json:"supportedEffortLevels"`
}

// listModels are the models for agent-desk's pickers, with their efforts.
// The default has its own place in the pickers; the model it stands for
// is marked as the default, so its efforts show for it.
func listModels(wire []wireModel) []agent.Model {
	def := ""
	for _, m := range wire {
		if m.Value == "default" {
			def = m.ResolvedModel
		}
	}
	var out []agent.Model
	for _, m := range wire {
		if m.Value == "" || m.Value == "default" {
			continue
		}
		md := agent.Model{ID: m.Value, Name: firstNonEmpty(m.DisplayName, m.Value), Runs: m.ResolvedModel,
			IsDefault: def != "" && m.ResolvedModel == def}
		if m.SupportsEffort {
			for _, e := range m.EffortLevels {
				if effortOf(e) != "" {
					md.Efforts = append(md.Efforts, e)
				}
			}
		}
		out = append(out, md)
	}
	return out
}
