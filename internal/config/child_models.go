package config

import (
	"strings"

	"agent-desk/internal/agent"
)

// ChildModels are the models the agents a session starts run, by agent;
// an empty one is the agent's default.
type ChildModels struct {
	Codex       string `json:"codex,omitempty"`
	Claude      string `json:"claude,omitempty"`
	Antigravity string `json:"antigravity,omitempty"`
}

// ChildModel is the model the children of agent p run: "" for its default.
func (s Settings) ChildModel(p agent.Provider) string {
	switch p {
	case agent.Claude:
		return strings.TrimSpace(s.ChildModels.Claude)
	case agent.Codex:
		return strings.TrimSpace(s.ChildModels.Codex)
	case agent.Antigravity:
		return strings.TrimSpace(s.ChildModels.Antigravity)
	default:
		return ""
	}
}

// Of points at the model chosen for agent p's children.
func (m *ChildModels) Of(p agent.Provider) *string {
	switch p {
	case agent.Claude:
		return &m.Claude
	case agent.Antigravity:
		return &m.Antigravity
	default:
		return &m.Codex
	}
}
