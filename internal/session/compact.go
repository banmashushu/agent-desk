package session

import (
	"context"
	"slices"

	"agent-desk/internal/agent"
)

// compactRequest stands for a compaction among the messages that wait.
var compactRequest = outgoing{compact: true}

// compact has the agent compact its context, after what the user asked of
// it before.
func (a *actor) compact(ctx context.Context) {
	c, isCompacter := a.sess.(agent.Compacter)
	switch {
	case a.queuesWhileBusy(), a.sess != nil && !isCompacter:
		// Claude and Antigravity compact on a "/compact" message, which
		// waits behind a running turn as any message does.
		a.send(ctx, outgoing{text: "/compact", control: true})
	case a.sess == nil:
		// Codex compacts via an RPC on the resumed thread: start or resume
		// it first, then compact after the messages already waiting.
		a.queued = append(a.queued, compactRequest)
		a.setStatus(agent.StatusWorking)
		if a.cancelStart == nil {
			a.beginStart(ctx)
		}
	case a.meta.Status.Busy() || a.compacting || len(a.afterTurn) > 0:
		a.afterTurn = append(a.afterTurn, compactRequest)
	default:
		a.runCompact(ctx, c)
	}
}

// runCompact asks the agent to compact, which it does in a turn of its
// own; it reports whether that turn is on its way.
func (a *actor) runCompact(ctx context.Context, c agent.Compacter) bool {
	a.setStatus(agent.StatusWorking)
	cctx, cancel := context.WithTimeout(ctx, interruptTimeout)
	defer cancel()
	if err := c.Compact(cctx); err != nil {
		a.m.opts.Logger.Warn("session: compact failed", "session", a.id, "error", err)
		a.noteAgentError(err.Error())
		a.setStatus(agent.StatusFailed)
		return false
	}
	a.compacting = true
	return true
}

// dispatch hands the agent what waited for it, in order. Messages may
// follow each other into one turn, but a compaction runs only between
// turns, and what follows it waits for its turn to end.
func (a *actor) dispatch(ctx context.Context, outs []outgoing, running bool) {
	for i, out := range outs {
		if a.sess == nil {
			if hasMessage(outs[i:]) {
				a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteNotSent})
			}
			return
		}
		switch {
		case !out.compact && a.staleStart && !running:
			a.restartFor(ctx, outs[i:])
			return
		case out.compact && running:
			a.afterTurn = append(a.afterTurn, outs[i:]...)
			return
		case out.compact:
			c, ok := a.sess.(agent.Compacter)
			if ok && a.runCompact(ctx, c) {
				a.afterTurn = append(a.afterTurn, outs[i+1:]...)
				return
			}
		case running && a.queuesWhileBusy():
			a.hold(nil, out) // the transcript has it already
		default:
			if !a.meta.Status.Busy() {
				a.setStatus(agent.StatusWorking) // a turn ended since it was sent
			}
			running = a.deliver(ctx, out, running) || running
		}
	}
}

// restartFor starts the agent again with the session's settings, which
// the running one kept, before it takes outs, already in the transcript.
// While its background tasks run it cannot: they wait in the queue.
func (a *actor) restartFor(ctx context.Context, outs []outgoing) {
	if a.backgroundRunning() > 0 {
		for _, out := range outs {
			if !out.compact { // only Codex compacts so, and it runs no such tasks
				a.hold(nil, out)
			}
		}
		return
	}
	a.dropSession()
	a.staleStart = false
	a.queued = append(a.queued, outs...)
	if !a.meta.Status.Busy() {
		a.setStatus(agent.StatusWorking)
	}
	a.beginStart(ctx)
}

// releaseAfterTurn hands on what waited for the agent's turn once it is
// over; if the agent went with it, the messages are noted as not sent.
func (a *actor) releaseAfterTurn(ctx context.Context) {
	if a.meta.Status.Busy() {
		return
	}
	a.compacting = false
	if len(a.afterTurn) == 0 || ctx.Err() != nil {
		return
	}
	if a.sess == nil {
		a.dropAfterTurn()
		return
	}
	outs := a.afterTurn
	a.afterTurn = nil
	a.dispatch(ctx, outs, false)
}

// dropAfterTurn gives up what waited for the agent's turn to end.
func (a *actor) dropAfterTurn() {
	if hasMessage(a.afterTurn) {
		a.appendItem(agent.Item{ID: "n-" + newID(), Kind: agent.ItemNote, Local: true, Code: agent.NoteNotSent})
	}
	a.afterTurn = nil
}

// hasMessage reports whether outs hold a message, not only compactions.
func hasMessage(outs []outgoing) bool {
	return slices.ContainsFunc(outs, func(o outgoing) bool { return !o.compact })
}
