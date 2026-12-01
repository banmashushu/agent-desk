package claude

import (
	"slices"

	"agent-desk/internal/agent"
)

// inBackground reports whether t runs, or ran, in the background: as
// Claude Code's set of live background tasks says, or, from a Claude Code
// that sends none, as its task's own messages do.
func (s *session) inBackground(t task) bool {
	if s.sawLiveSet {
		return t.shown
	}
	if t.backgrounded != nil {
		return *t.backgrounded
	}
	return !t.awaited
}

// endForegroundTasksLocked forgets the tasks of the turn that just ended:
// all that is left of them runs in the background.
func (s *session) endForegroundTasksLocked() {
	for id, t := range s.running {
		if !s.inBackground(t) && !t.live {
			delete(s.running, id)
		}
	}
	s.reportTasksLocked()
}

// forgetEndedTasksLocked drops the tasks that ended, as the user's turn
// begins: they were shown until then.
func (s *session) forgetEndedTasksLocked() {
	for id, t := range s.running {
		if !t.info.Running() {
			delete(s.running, id)
		}
	}
	s.reportTasksLocked()
}

// reportTasksLocked reports the tasks in the background, in the order they
// started, when they changed.
func (s *session) reportTasksLocked() {
	var list []task
	for _, t := range s.running {
		if s.inBackground(t) {
			list = append(list, t)
		}
	}
	slices.SortFunc(list, func(a, b task) int { return a.seq - b.seq })
	out := make([]agent.BackgroundTask, len(list))
	for i, t := range list {
		out[i] = t.info
	}
	if slices.Equal(out, s.background) {
		return
	}
	s.background = out
	s.emitLocked(agent.BackgroundTasks{Tasks: slices.Clone(out)})
}
