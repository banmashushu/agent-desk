package view

import (
	"github.com/lobehub/lobe-mygo/pkg/display"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// statusLabel says what a session is doing.
func statusLabel(s agent.Status) string {
	switch s {
	case agent.StatusWorking:
		return locales.StatusWorking()
	case agent.StatusWaiting:
		return locales.StatusWaiting()
	case agent.StatusDone:
		return locales.StatusDone()
	case agent.StatusFailed:
		return locales.StatusFailed()
	case agent.StatusInterrupted:
		return locales.StatusInterrupted()
	default:
		return locales.StatusIdle()
	}
}

// avatarState is the pose of a session's avatar.
func avatarState(s agent.Status) display.AgentState {
	switch s {
	case agent.StatusWorking:
		return display.AgentWorking
	case agent.StatusWaiting:
		return display.AgentWaiting
	case agent.StatusDone:
		return display.AgentDone
	case agent.StatusFailed, agent.StatusInterrupted:
		return display.AgentBlocked
	default:
		return display.AgentIdle
	}
}

// statusTagColor colors a session's status tag.
func statusTagColor(s agent.Status) display.TagColor {
	switch s {
	case agent.StatusWorking:
		return display.TagProcessing
	case agent.StatusWaiting:
		return display.TagWarning
	case agent.StatusDone:
		return display.TagSuccess
	case agent.StatusFailed, agent.StatusInterrupted:
		return display.TagError
	default:
		return ""
	}
}

// providerName is the name shown for a provider.
func providerName(p agent.Provider) string {
	switch p {
	case agent.Claude:
		return "Claude"
	case agent.Codex:
		return "Codex"
	case agent.Antigravity:
		return "Antigravity"
	default:
		return string(p)
	}
}

// sessionTitle names a session; a new one is named after its first message.
func sessionTitle(s agent.Snapshot) string {
	if s.Title == "" {
		return locales.SessionUntitled()
	}
	return s.Title
}
