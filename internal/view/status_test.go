package view

import (
	"testing"

	"github.com/lobehub/lobe-mygo/pkg/display"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestStatusPresentation(t *testing.T) {
	cases := []struct {
		status agent.Status
		label  string
		avatar display.AgentState
		tag    display.TagColor
	}{
		{agent.StatusIdle, locales.StatusIdle(), display.AgentIdle, ""},
		{agent.StatusWorking, locales.StatusWorking(), display.AgentWorking, display.TagProcessing},
		{agent.StatusWaiting, locales.StatusWaiting(), display.AgentWaiting, display.TagWarning},
		{agent.StatusDone, locales.StatusDone(), display.AgentDone, display.TagSuccess},
		{agent.StatusFailed, locales.StatusFailed(), display.AgentBlocked, display.TagError},
		{agent.StatusInterrupted, locales.StatusInterrupted(), display.AgentBlocked, display.TagError},
	}
	for _, tc := range cases {
		if got := statusLabel(tc.status); got != tc.label {
			t.Errorf("statusLabel(%d) = %q, want %q", tc.status, got, tc.label)
		}
		if got := avatarState(tc.status); got != tc.avatar {
			t.Errorf("avatarState(%d) = %v, want %v", tc.status, got, tc.avatar)
		}
		if got := statusTagColor(tc.status); got != tc.tag {
			t.Errorf("statusTagColor(%d) = %q, want %q", tc.status, got, tc.tag)
		}
	}
}

func TestProviderName(t *testing.T) {
	cases := map[agent.Provider]string{
		agent.Claude:      "Claude",
		agent.Codex:       "Codex",
		agent.Antigravity: "Antigravity",
		"other":           "Other",
		"cursor-agent":    "Cursor Agent",
	}
	for p, want := range cases {
		if got := providerName(p); got != want {
			t.Errorf("providerName(%q) = %q, want %q", p, got, want)
		}
	}
}
