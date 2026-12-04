package config

import (
	"maps"
	"strings"

	"agent-desk/internal/agent"
)

// ChildModels are the models the agents a session starts run, by agent;
// an empty one is the agent's default.
type ChildModels struct {
	Codex       string                    `json:"codex,omitempty"`
	Claude      string                    `json:"claude,omitempty"`
	Antigravity string                    `json:"antigravity,omitempty"`
	Extra       map[agent.Provider]string `json:"extra,omitempty"`
}

// Clone returns a copy of m whose Extra map can be modified independently.
func (m ChildModels) Clone() ChildModels {
	if len(m.Extra) > 0 {
		m.Extra = maps.Clone(m.Extra)
	} else {
		m.Extra = nil
	}
	return m
}

// ChildModel is the model the children of agent p run: "" for its default.
func (s Settings) ChildModel(p agent.Provider) string {
	return strings.TrimSpace(s.ChildModels.Get(p))
}

// Get returns the configured child model for agent p, or "" for its default.
func (m ChildModels) Get(p agent.Provider) string {
	switch p {
	case agent.Claude:
		return m.Claude
	case agent.Codex:
		return m.Codex
	case agent.Antigravity:
		return m.Antigravity
	default:
		return m.Extra[p]
	}
}

// Set updates the configured child model for agent p.
func (m *ChildModels) Set(p agent.Provider, model string) {
	switch p {
	case agent.Claude:
		m.Claude = model
	case agent.Codex:
		m.Codex = model
	case agent.Antigravity:
		m.Antigravity = model
	default:
		if strings.TrimSpace(model) == "" {
			delete(m.Extra, p)
			if len(m.Extra) == 0 {
				m.Extra = nil
			}
			return
		}
		if m.Extra == nil {
			m.Extra = map[agent.Provider]string{}
		}
		m.Extra[p] = model
	}
}

// Of points at the model chosen for built-in agent p's children.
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
