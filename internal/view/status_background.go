package view

import (
	"strconv"

	"github.com/lobehub/lobe-mygo/pkg/display"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// inBackground reports whether s's turn is over, as done or idle, while
// tasks of its agent still run in the background. A failed or stopped
// turn still shows as such.
func inBackground(s agent.Snapshot) bool {
	return (s.Status == agent.StatusDone || s.Status == agent.StatusIdle) && s.BackgroundRunning() > 0
}

// avatarStatus is the status a session's avatar shows: at work while its
// agent's tasks run in the background.
func avatarStatus(s agent.Snapshot) agent.Status {
	if inBackground(s) {
		return agent.StatusWorking
	}
	return s.Status
}

// atWork reports whether s's agent works: in a turn, or in the background.
func atWork(s agent.Snapshot) bool {
	return s.AtWork()
}

// sessionStatus says what a session is doing: its status, or that its
// agent works on in the background.
func sessionStatus(s agent.Snapshot) string {
	if inBackground(s) {
		return locales.StatusBackground(strconv.Itoa(s.BackgroundRunning()))
	}
	return statusLabel(s.Status)
}

// sessionStatusColor colors sessionStatus's tag.
func sessionStatusColor(s agent.Snapshot) display.TagColor {
	if inBackground(s) {
		return display.TagProcessing
	}
	return statusTagColor(s.Status)
}
