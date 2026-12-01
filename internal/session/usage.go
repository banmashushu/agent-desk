package session

import (
	"time"

	"agent-desk/internal/agent"
)

// timeWork adds up how long the agent works: while it is working, not
// while it waits for the user.
func (a *actor) timeWork(next agent.Status, now time.Time) {
	working, was := next == agent.StatusWorking, a.meta.Status == agent.StatusWorking
	switch {
	case working && !was:
		a.workingSince = now
	case !working && was && !a.workingSince.IsZero():
		a.meta.Usage.Work += now.Sub(a.workingSince)
		a.workingSince = time.Time{}
	}
}

// addUsage adds a turn's tokens, or takes the session's whole as the
// agent counts it, and records the latest context window fill. What the
// session newly used is put on today, for the daily trend.
func (a *actor) addUsage(e agent.UsageReported) {
	before := a.meta.Usage.Tokens()
	a.foldUsage(e)
	if used := a.meta.Usage.Tokens() - before; used > 0 {
		today := a.m.opts.Now().Format(agent.DayLayout)
		a.meta.Usage = a.meta.Usage.WithDaily(today, used)
	}
}

func (a *actor) foldUsage(e agent.UsageReported) {
	u := e.Usage
	if u.ContextWindow > 0 {
		a.meta.Usage.ContextUsed = u.ContextUsed
		a.meta.Usage.ContextWindow = u.ContextWindow
	}
	if e.Total {
		// The agent's own count; never less than kept, as one that starts
		// again may count from nothing.
		a.meta.Usage.Input = max(a.meta.Usage.Input, u.Input)
		a.meta.Usage.Cached = max(a.meta.Usage.Cached, u.Cached)
		a.meta.Usage.Output = max(a.meta.Usage.Output, u.Output)
		return
	}
	a.meta.Usage.Input += u.Input
	a.meta.Usage.Cached += u.Cached
	a.meta.Usage.Output += u.Output
}
