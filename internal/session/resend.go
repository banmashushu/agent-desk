package session

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// A message the user accepted to send once the running turn stops (Edit &
// Resend, or a queued message sent now) is written to the store's resends
// before the user is told it was taken (Manager.InterruptAndSend,
// SendQueuedNow). The record is the message's copy of last resort, so it
// is forgotten only once:
//
//   - the agent took it (its Send returned nil) and the transcript holds it
//     on disk; when the agent took it but the transcript could not be
//     written, the record is marked Sent instead, and the next start puts
//     the message in the transcript before forgetting it; or
//   - the user dropped it: stopped the session, took it off the queue, or
//     archived the session.
//
// Being in the transcript is not being sent: a message recorded there whose
// agent never took it (it was waiting for the agent to start, the agent
// went away, or agent-desk stopped) comes back queued at the next start, for
// the user to send or drop, and sending it adds no second transcript row.
//
// This is at least once, with the user in the loop, not exactly once: if
// agent-desk stops after the agent's Send took the message but before its
// record is forgotten, the message comes back queued though the agent may
// have it.

// ErrNotKept is returned when a message to send once the turn stops could
// not be written down: it was not taken, and the composer keeps it.
var ErrNotKept = errors.New("session: the message could not be saved")

// keptQueuePrefix starts the queue ID of a message kept as a record: the
// record's ID follows, so the message keeps one name in the queue across
// clicks and restarts. Other queued entries start "q-".
const keptQueuePrefix = "k-"

// resendItemID is the transcript ID of the message kept as rid.
func resendItemID(rid string) string { return "u-r" + rid }

// keptEntry is a user's message kept on disk as rid until the agent took it.
// Its transcript row is out.itemID when the message has one (or gets one
// under that ID), else one named after rid: the same row it is posted under
// whenever it goes, so it never shows twice.
func keptEntry(out outgoing, rid string) queuedEntry {
	out.resendID = rid
	if out.itemID == "" {
		out.itemID = resendItemID(rid)
	}
	out.user = true
	return queuedEntry{
		id:    keptQueuePrefix + rid,
		out:   out,
		items: []agent.Item{{ID: out.itemID, Kind: agent.ItemUser, Text: out.text, Files: out.files}},
	}
}

// userEntry reports whether q is the user's own queued message, not one
// agent-desk delivered (a task, a child's result): one waiting to be
// posted with its user item, or one posted as the user's and held again
// (dispatch, restartFor), whose row the transcript has already.
func userEntry(q queuedEntry) bool {
	if q.onPersisted != nil || q.out.empty() {
		return false
	}
	switch len(q.items) {
	case 0:
		return q.out.user && q.out.itemID != ""
	case 1:
		return q.items[0].Kind == agent.ItemUser
	}
	return false
}

// keep turns the user's queued message q into one kept as rid. One not yet
// posted gets the row named after rid; one posted already keeps its row.
func (q queuedEntry) keep(rid string) queuedEntry {
	q.out.resendID = rid
	q.out.user = true
	if len(q.items) == 1 {
		item := q.items[0]
		item.ID = resendItemID(rid)
		q.items = []agent.Item{item}
		q.out.itemID = item.ID
	}
	return q
}

// queuedResendID is the record ID a user's queued message gets when it is
// sent now: fixed by its queue ID, so every click names the same record.
func queuedResendID(queueID string) (rid string, kept bool) {
	if r, ok := strings.CutPrefix(queueID, keptQueuePrefix); ok {
		return r, true
	}
	return strings.TrimPrefix(queueID, "q-"), false
}

// keepResend writes out down for session id as rid, with its transcript row
// out.itemID, before the user hears it was taken. Writing the same rid
// again keeps the one record as it was; created says whether this call
// made it.
func (m *Manager) keepResend(id, rid string, out outgoing) (created bool, err error) {
	created, err = m.opts.Store.KeepResend(id, store.Resend{ID: rid, Text: out.text, Files: out.files, ItemID: out.itemID})
	if err != nil {
		m.opts.Logger.Warn("session: saving a message to send failed", "session", id, "error", err)
		return false, fmt.Errorf("%w: %w", ErrNotKept, err)
	}
	return created, nil
}

// restoreResends brings back the messages kept from before agent-desk
// stopped. One the agent never took is queued again, even when the
// transcript (on disk) has it: nothing sends it until the user does. One
// marked Sent goes into the transcript if it is not there yet, and is then
// forgotten; it is never sent again.
func (a *actor) restoreResends() []queuedEntry {
	list, err := a.m.opts.Store.Resends(a.id)
	if err != nil {
		a.m.opts.Logger.Warn("session: reading the messages to send failed", "session", a.id, "error", err)
		return nil
	}
	var out []queuedEntry
	for _, r := range list {
		o, err := newOutgoing(r.Text, r.Files)
		if err != nil {
			a.dropResend(r.ID)
			continue
		}
		o.itemID = r.ItemID // its row, when it has one already
		e := keptEntry(o, r.ID)
		if !r.Sent {
			e.awaitUser = true // goes only when the user says so
			out = append(out, e)
			continue
		}
		// a.ids holds only what was read from disk here.
		if !a.ids[e.items[0].ID] {
			if a.appendItem(e.items[0]) != nil || a.syncLog() != nil || a.log == nil {
				continue // still the only copy: kept for the next start
			}
		}
		a.dropResend(r.ID)
	}
	return out
}

// dropResend forgets the kept message rid.
func (a *actor) dropResend(rid string) {
	if rid == "" {
		return
	}
	if err := a.m.opts.Store.RemoveResend(a.id, rid); err != nil {
		a.m.opts.Logger.Warn("session: forgetting a sent message failed", "session", a.id, "error", err)
	}
}

// resendTaken follows a kept message the agent took: forgotten when the
// transcript holds it, else marked sent, so its text survives.
func (a *actor) resendTaken(out outgoing) {
	if out.resendID == "" {
		return
	}
	if out.logged {
		a.dropResend(out.resendID)
		return
	}
	if err := a.m.opts.Store.MarkResendSent(a.id, out.resendID); err != nil {
		a.m.opts.Logger.Warn("session: noting a sent message failed", "session", a.id, "error", err)
	}
}

// postEntry posts a queued message. A kept one keeps its record until the
// agent takes it (see resendTaken).
func (a *actor) postEntry(ctx context.Context, q queuedEntry) {
	a.postWithAck(ctx, q.items, q.out, q.onPersisted)
}

// dropKept forgets the records of the kept messages among outs, which the
// user dropped.
func (a *actor) dropKept(outs ...outgoing) {
	for _, o := range outs {
		a.dropResend(o.resendID)
	}
}

// dropEntries forgets the kept messages among qs, which the user dropped.
func (a *actor) dropEntries(qs ...queuedEntry) {
	for _, q := range qs {
		a.dropResend(q.out.resendID)
	}
}

// holdsResend reports whether a message kept as rid still waits here to be
// taken by the agent.
func (a *actor) holdsResend(rid string) bool {
	if rid == "" {
		return false
	}
	if a.sendAfterInterrupt != nil && a.sendAfterInterrupt.out.resendID == rid {
		return true
	}
	for _, q := range a.pendingQueue {
		if q.out.resendID == rid {
			return true
		}
	}
	for _, list := range [][]outgoing{a.queued, a.afterTurn} {
		for _, o := range list {
			if o.resendID == rid {
				return true
			}
		}
	}
	return false
}

// rekeepQueued keeps in the queue the kept messages among outs, which wait
// for an agent start that is being given up: they are not the user's to
// lose.
func (a *actor) rekeepQueued(outs []outgoing) {
	var kept []queuedEntry
	for _, o := range outs {
		if o.resendID != "" {
			kept = append(kept, keptEntry(o, o.resendID))
		}
	}
	a.pendingQueue = append(kept, a.pendingQueue...)
}
