package session

import (
	"context"
	"slices"
	"time"

	"agent-desk/internal/agent"
)

// defaultBackgroundGrace is how long a session whose background work ended
// waits for the turn its agent starts on its own to report that work,
// before its turn counts as over.
const defaultBackgroundGrace = 20 * time.Second

// cmdBackgroundSettled says the grace after the session's background work
// ended is up: gen is the agent it was armed for, turns how many turns it
// had started then.
type cmdBackgroundSettled struct{ gen, turns int }

// backgroundRunning is how many of the agent's background tasks run.
func (a *actor) backgroundRunning() int {
	return agent.Snapshot{Background: a.background}.BackgroundRunning()
}

// backgroundChanged takes the agent's background tasks. Once the last of
// them ends between turns, the agent usually starts a turn of its own to
// report what they did: the session's turn counts as over only if none
// comes within the grace, so no one takes what it said before for its
// result.
func (a *actor) backgroundChanged(tasks []agent.BackgroundTask) {
	was := a.backgroundRunning()
	a.background = tasks
	if was == 0 || a.backgroundRunning() > 0 || a.meta.Status.Busy() {
		return
	}
	a.reportDue = true
	gen, turns := a.gen, a.turns
	time.AfterFunc(a.m.opts.BackgroundGrace, func() {
		a.inbox.push(cmdBackgroundSettled{gen: gen, turns: turns})
	})
}

// backgroundSettled ends the session's turn for those who watch turns,
// unless the agent started another, or works again, since.
func (a *actor) backgroundSettled(c cmdBackgroundSettled) {
	if c.gen != a.gen || c.turns != a.turns || a.meta.Status.Busy() || a.backgroundRunning() > 0 {
		return
	}
	a.reportDue = false
	a.turnOver()
}

// LoadBackgroundTask reads the live or completed transcript/output for a
// background task owned by sessionID.
func (m *Manager) LoadBackgroundTask(ctx context.Context, sessionID, taskID string) (agent.BackgroundTaskDetail, error) {
	a, err := m.actor(sessionID)
	if err != nil {
		return agent.BackgroundTaskDetail{}, err
	}
	snap := *a.published.Load()
	var task agent.BackgroundTask
	for _, t := range snap.Background {
		if t.ID == taskID {
			task = t
			break
		}
	}
	if task.ID == "" {
		task.ID = taskID
	}
	var providerID string
	for _, sm := range m.opts.Store.List() {
		if sm.ID == sessionID {
			providerID = sm.ProviderID
			break
		}
	}
	loader, ok := m.opts.Drivers[snap.Provider].(agent.BackgroundTaskLoader)
	if !ok {
		return agent.BackgroundTaskDetail{TaskID: taskID, Prompt: task.Prompt}, nil
	}
	return loader.LoadBackgroundTask(ctx, snap.Cwd, providerID, task)
}

// stopBackground notes the tasks that still run as stopped, as they went
// with the agent's process; the ended ones show until the user's next turn.
func stopBackground(tasks []agent.BackgroundTask) []agent.BackgroundTask {
	if len(tasks) == 0 {
		return nil
	}
	now := time.Now()
	out := slices.Clone(tasks)
	for i := range out {
		if out[i].Running() {
			out[i].Status, out[i].Stopped = "stopped", now
		}
	}
	return out
}
