package session

import (
	"context"
	"slices"

	"agent-desk/internal/agent"
)

// Every message for the agent, the user's or one delivered to the session,
// goes out through post, or waits in pendingQueue until releaseHeld lets
// it: so none reaches an agent that runs with settings the user left.

// send hands on the user's message, or queues it while it may not go.
func (a *actor) send(ctx context.Context, out outgoing) {
	// The user writes again: what came back after a restart goes first, in
	// its order, as the user now lets it.
	a.confirmRestored()
	items := []agent.Item{{Kind: agent.ItemUser, Text: out.text, Files: out.files}}
	// Claude and Antigravity run one turn at a time (no mid-turn steering),
	// so follow-ups wait in a visible queue until the turn finishes.
	if a.queuesWhileBusy() && a.meta.Status.Busy() {
		a.hold(items, out)
		return
	}
	a.postOrHold(ctx, items, out)
}

// deliverNotes hands on a message delivered to the session, as a task or
// a child's result, with the notes the transcript shows for it.
func (a *actor) deliverNotes(ctx context.Context, notes []agent.Item, out outgoing, onPersisted func()) {
	a.postOrHoldWithAck(ctx, notes, out, onPersisted)
}

// postOrHold posts the message, unless the agent must first start again
// with new settings and cannot yet: then it waits its turn in the queue.
func (a *actor) postOrHold(ctx context.Context, items []agent.Item, out outgoing) {
	a.postOrHoldWithAck(ctx, items, out, nil)
}

func (a *actor) postOrHoldWithAck(ctx context.Context, items []agent.Item, out outgoing, onPersisted func()) {
	if !out.empty() && (a.restartBlocked() || len(a.pendingQueue) > 0 && !a.meta.Status.Busy()) {
		a.holdWithAck(items, out, onPersisted)
		a.releaseHeld(ctx)
		return
	}
	a.postWithAck(ctx, items, out, onPersisted)
}

// postOrHoldEntry is postOrHold for a queued entry, which keeps its record
// until it goes.
func (a *actor) postOrHoldEntry(ctx context.Context, e queuedEntry) {
	if !e.out.empty() && (a.restartBlocked() || len(a.pendingQueue) > 0 && !a.meta.Status.Busy()) {
		a.pendingQueue = append(a.pendingQueue, e)
		a.releaseHeld(ctx)
		return
	}
	a.postEntry(ctx, e)
}

// hold queues a message; items are what to record of it once it goes.
func (a *actor) hold(items []agent.Item, out outgoing) {
	a.holdWithAck(items, out, nil)
}

func (a *actor) holdWithAck(items []agent.Item, out outgoing, onPersisted func()) {
	a.pendingQueue = append(a.pendingQueue, queuedEntry{id: "q-" + newID(), out: out, items: items, onPersisted: onPersisted})
}

// restartBlocked reports whether the running agent kept settings it takes
// only by starting again, which it cannot do now: a turn of its runs, or
// tasks of its run in the background and would end with it. A running turn
// that keeps a permission or plan mode the agent takes from its next turn
// holds messages too, so none steers into the turn with the old settings.
func (a *actor) restartBlocked() bool {
	if a.nextTurnSettings && a.sess != nil && a.meta.Status.Busy() {
		return true
	}
	return a.staleStart && a.sess != nil && (a.meta.Status.Busy() || a.backgroundRunning() > 0)
}

// releaseHeld posts the first queued message once nothing holds it: no
// turn runs and the agent need not wait to start again. post starts the
// agent again first if its settings are stale. The rest follow as each
// turn ends. It reports whether it posted one.
//
// Messages brought back after a restart (awaitUser) are passed over: a
// changed setting, a child's result, a turn's end or background work
// settling is no word from the user to send them. They keep their place
// and go when the user sends one now, or sends a new message (send).
func (a *actor) releaseHeld(ctx context.Context) bool {
	if len(a.pendingQueue) == 0 || a.meta.Status.Busy() || a.restartBlocked() || ctx.Err() != nil {
		return false
	}
	i := slices.IndexFunc(a.pendingQueue, func(q queuedEntry) bool { return !q.awaitUser })
	if i < 0 {
		return false
	}
	next := a.pendingQueue[i]
	a.pendingQueue = slices.Delete(slices.Clone(a.pendingQueue), i, i+1)
	a.postEntry(ctx, next)
	return true
}

// confirmRestored lets the messages brought back after a restart go, in
// their order, as the user sent a new message.
func (a *actor) confirmRestored() {
	for i := range a.pendingQueue {
		a.pendingQueue[i].awaitUser = false
	}
}
