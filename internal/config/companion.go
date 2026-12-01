package config

import (
	"strings"

	"agent-desk/internal/agent"
)

// Companion configures the user's pinned personal assistant ("Dot") at the top
// of the sidebar: custom display name, avatar image, driving engine, persona
// instructions, and whether scheduled Automations deliver briefings into it.
type Companion struct {
	Name               string         `json:"name,omitempty"`
	Provider           agent.Provider `json:"provider,omitempty"`
	Model              string         `json:"model,omitempty"`
	Effort             string         `json:"effort,omitempty"`
	AvatarPath         string         `json:"avatarPath,omitempty"`
	SessionID          string         `json:"sessionId,omitempty"`
	DeliverAutomations bool           `json:"deliverAutomations,omitempty"`
	Instructions       string         `json:"instructions,omitempty"`
}

// DefaultCompanion returns the initial companion configuration.
func DefaultCompanion() Companion {
	return Companion{
		Name:               "Dot",
		DeliverAutomations: true,
	}
}

// EffectiveName returns the configured companion name, falling back to "Dot".
func (c Companion) EffectiveName() string {
	if s := strings.TrimSpace(c.Name); s != "" {
		return s
	}
	return "Dot"
}
