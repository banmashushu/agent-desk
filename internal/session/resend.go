package session

import (
	"encoding/json"

	"agent-desk/internal/agent"
)

// A message the user accepted to send once the running turn stops (Edit &
// Resend, or a queued message sent now) is kept in the session's metadata
// until it goes out: when the agent goes away first, it is sent once the
// session is idle; when agent-desk stops first, it comes back queued.

// resendRecord is how a durable message is stored.
type resendRecord struct {
	Text  string   `json:"text,omitempty"`
	Files []string `json:"files,omitempty"`
}

// encodeResend is the durable messages waiting to go, oldest first: the
// one sent after the interrupted turn, then those queued.
func (a *actor) encodeResend() string {
	var recs []resendRecord
	add := func(q queuedEntry) {
		if q.durable && !q.out.empty() {
			recs = append(recs, resendRecord{Text: q.out.text, Files: q.out.files})
		}
	}
	if a.sendAfterInterrupt != nil {
		add(*a.sendAfterInterrupt)
	}
	for _, q := range a.pendingQueue {
		add(q)
	}
	if len(recs) == 0 {
		return ""
	}
	b, err := json.Marshal(recs)
	if err != nil {
		return ""
	}
	return string(b)
}

// decodeResend is the durable messages stored, queued again: nothing sends
// them until the user sends, or sends one now.
func decodeResend(raw string) []queuedEntry {
	if raw == "" {
		return nil
	}
	var recs []resendRecord
	if err := json.Unmarshal([]byte(raw), &recs); err != nil {
		return nil
	}
	out := make([]queuedEntry, 0, len(recs))
	for _, r := range recs {
		o, err := newOutgoing(r.Text, r.Files)
		if err != nil {
			continue
		}
		out = append(out, durableEntry(o))
	}
	return out
}

// durableEntry is a user's message that is kept until it goes out.
func durableEntry(out outgoing) queuedEntry {
	return queuedEntry{
		id:      "q-" + newID(),
		out:     out,
		items:   []agent.Item{{Kind: agent.ItemUser, Text: out.text, Files: out.files}},
		durable: true,
	}
}

// keepResend moves the message waiting for an interrupted turn to the
// front of the queue, when it is one the user asked for: it reports
// whether it did.
func (a *actor) keepResend() bool {
	q := a.sendAfterInterrupt
	a.sendAfterInterrupt = nil
	if q == nil || !q.durable || q.out.empty() {
		return false
	}
	a.pendingQueue = append([]queuedEntry{*q}, a.pendingQueue...)
	return true
}

// durableOnly keeps only the user's durable messages of the queue.
func durableOnly(queue []queuedEntry) []queuedEntry {
	var out []queuedEntry
	for _, q := range queue {
		if q.durable {
			out = append(out, q)
		}
	}
	return out
}
