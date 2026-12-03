package session

import (
	"context"
	"errors"
	"fmt"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// A message the user accepted to send once the running turn stops (Edit &
// Resend, or a queued message sent now) is written to the store's resends
// before the user is told it was taken (Manager.InterruptAndSend,
// SendQueuedNow), and forgotten once it is in the transcript or the user
// dropped it: stopped the session, or took it off the queue. When the agent
// goes away first, it is still sent; when agent-desk stops first, it comes
// back queued, for the user to send or drop. Its transcript item is named
// after its record, so one already in the transcript is never sent twice.

// ErrNotKept is returned when a message to send once the turn stops could
// not be written down: it was not taken, and the composer keeps it.
var ErrNotKept = errors.New("session: the message could not be saved")

// resendItemID is the transcript ID of the message kept as rid.
func resendItemID(rid string) string { return "u-r" + rid }

// keptEntry is a user's message kept on disk as rid until it goes out.
func keptEntry(out outgoing, rid string) queuedEntry {
	return queuedEntry{
		id:       "q-" + newID(),
		out:      out,
		items:    []agent.Item{{ID: resendItemID(rid), Kind: agent.ItemUser, Text: out.text, Files: out.files}},
		resendID: rid,
	}
}

// keepResend writes out down for session id, before the user hears it was
// taken. It returns the record's ID.
func (m *Manager) keepResend(id string, out outgoing) (string, error) {
	rid := newID()
	if err := m.opts.Store.AddResend(id, store.Resend{ID: rid, Text: out.text, Files: out.files}); err != nil {
		m.opts.Logger.Warn("session: saving a message to send failed", "session", id, "error", err)
		return "", fmt.Errorf("%w: %w", ErrNotKept, err)
	}
	return rid, nil
}

// restoreResends queues again the messages kept from before agent-desk
// stopped: nothing sends them until the user sends, or sends one now. One
// whose item the transcript holds already went, and is forgotten.
func (a *actor) restoreResends() []queuedEntry {
	list, err := a.m.opts.Store.Resends(a.id)
	if err != nil {
		a.m.opts.Logger.Warn("session: reading the messages to send failed", "session", a.id, "error", err)
		return nil
	}
	var out []queuedEntry
	for _, r := range list {
		o, err := newOutgoing(r.Text, r.Files)
		if err != nil || a.ids[resendItemID(r.ID)] {
			a.dropResend(r.ID)
			continue
		}
		out = append(out, keptEntry(o, r.ID))
	}
	return out
}

// dropResend forgets the kept message rid: it went out, or the user dropped it.
func (a *actor) dropResend(rid string) {
	if rid == "" {
		return
	}
	if err := a.m.opts.Store.RemoveResend(a.id, rid); err != nil {
		a.m.opts.Logger.Warn("session: forgetting a sent message failed", "session", a.id, "error", err)
	}
}

// postEntry posts a queued message, and forgets its record once the
// transcript holds it.
func (a *actor) postEntry(ctx context.Context, q queuedEntry) {
	a.postWithAck(ctx, q.items, q.out, q.onPersisted)
	a.dropResend(q.resendID)
}

// dropEntries forgets the kept messages among qs, which the user dropped.
func (a *actor) dropEntries(qs ...queuedEntry) {
	for _, q := range qs {
		a.dropResend(q.resendID)
	}
}
