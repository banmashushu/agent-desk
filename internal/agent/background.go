package agent

import (
	"context"
	"time"
)

// BackgroundTask is a task the agent runs in the background: an agent or a
// shell it left running past its turn, shown until the user's next turn
// once it ended.
type BackgroundTask struct {
	ID          string
	Description string
	// Kind is the agent's type, as "general-purpose", or "shell".
	Kind string
	// Status is "running" until the task ends: "completed", "failed",
	// "killed" and the like.
	Status string
	// LastTool is the tool it used last, ToolUses how many it used.
	LastTool string
	ToolUses int
	// Summary is what it last said it does, or did.
	Summary          string
	OutputFile       string
	Prompt           string
	Started, Stopped time.Time
}

// BackgroundTaskDetail is the full live or completed transcript/output of a
// background task (such as a Claude Code subagent or background shell).
type BackgroundTaskDetail struct {
	TaskID    string
	Model     string
	Prompt    string
	Items     []Item
	RawOutput string
	Usage     Usage
	Path      string
}

// BackgroundTaskLoader is a Driver that can load the live or completed
// transcript/output for one of its background tasks.
type BackgroundTaskLoader interface {
	LoadBackgroundTask(ctx context.Context, cwd, providerID string, task BackgroundTask) (BackgroundTaskDetail, error)
}

// Running reports whether the task still runs.
func (t BackgroundTask) Running() bool { return !TaskEnded(t.Status) }

// TaskEnded reports whether a task with status is over.
func TaskEnded(status string) bool {
	switch status {
	case "", "pending", "running", "paused":
		return false
	}
	return true
}

// BackgroundTasks reports the tasks the agent runs in the background, and
// those that ended since the user's last turn.
type BackgroundTasks struct{ Tasks []BackgroundTask }

// BackgroundRunning is how many of the session's background tasks run.
func (s Snapshot) BackgroundRunning() int {
	n := 0
	for _, t := range s.Background {
		if t.Running() {
			n++
		}
	}
	return n
}

// AtWork reports whether the session's agent works: in a turn, on tasks it
// runs in the background, or about to report on those that ended.
func (s Snapshot) AtWork() bool { return s.Status.Busy() || s.BackgroundRunning() > 0 || s.ReportDue }
