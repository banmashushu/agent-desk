// Package alerts finds what is worth telling the user about while
// agent-desk is in the background: an agent waiting for a yes, or a
// session that finished its turn.
package alerts

import (
	"strings"

	"agent-desk/internal/agent"
)

// maxDetail is how much of a reply an alert shows.
const maxDetail = 120

// Kind is what happened.
type Kind int

const (
	// Approval: an agent waits for the user's decision.
	Approval Kind = iota
	// Finished: a session the user started finished its turn.
	Finished
	// Failed: such a session's turn failed.
	Failed
)

// Alert is one thing to tell the user.
type Alert struct {
	// ID is the same for the same thing, so a newer alert of it replaces an
	// older one: "<session>/<approval>", or "<session>/done".
	ID        string
	Kind      Kind
	SessionID string
	// Session is the session's title, "" when it has none yet.
	Session string
	// Detail is the action to approve, or the start of the last reply.
	Detail string
}

// Watcher compares the sessions with how they were when it last looked.
// It is not safe for concurrent use.
type Watcher struct {
	primed    bool
	approvals map[string]bool
	busy      map[string]bool
}

// Look returns what changed since the last look. The first look only
// remembers, so what was already there at start is no news.
func (w *Watcher) Look(sessions []agent.Snapshot) []Alert {
	approvals, busy := map[string]bool{}, map[string]bool{}
	var out []Alert
	for _, s := range sessions {
		for _, a := range s.Approvals {
			key := s.ID + "/" + a.ID
			approvals[key] = true
			if w.primed && !w.approvals[key] {
				out = append(out, Alert{ID: key, Kind: Approval, SessionID: s.ID, Session: s.Title, Detail: a.Title})
			}
		}
		if s.AtWork() {
			if qID, qTitle, ok := activeAsyncQuestion(s); ok {
				key := s.ID + "/q/" + qID
				approvals[key] = true
				if w.primed && !w.approvals[key] {
					out = append(out, Alert{ID: key, Kind: Approval, SessionID: s.ID, Session: s.Title, Detail: shorten(qTitle)})
				}
			}
		}
		busy[s.ID] = s.AtWork() // done once its background work is too
		if w.primed && w.busy[s.ID] && !busy[s.ID] && s.ParentID == "" {
			if a, ok := finished(s); ok {
				out = append(out, a)
			}
		}
	}
	w.primed, w.approvals, w.busy = true, approvals, busy
	return out
}

// finished is the alert for a session whose turn just ended, unless the
// user stopped it.
func finished(s agent.Snapshot) (Alert, bool) {
	a := Alert{ID: s.ID + "/done", SessionID: s.ID, Session: s.Title, Detail: lastReply(s)}
	switch s.Status {
	case agent.StatusDone, agent.StatusIdle:
		a.Kind = Finished
	case agent.StatusFailed:
		a.Kind = Failed
	default:
		return Alert{}, false
	}
	return a, true
}

func lastReply(s agent.Snapshot) string {
	for i := len(s.Items) - 1; i >= 0; i-- {
		if it := s.Items[i]; it.Kind == agent.ItemAgent && strings.TrimSpace(it.Text) != "" {
			return shorten(strings.Join(strings.Fields(it.Text), " "))
		}
	}
	return ""
}

func activeAsyncQuestion(s agent.Snapshot) (id, title string, ok bool) {
	for i := len(s.Items) - 1; i >= 0; i-- {
		it := s.Items[i]
		if it.Kind == agent.ItemUser {
			return "", "", false
		}
		if it.Kind == agent.ItemAgent && len(it.Questions) > 0 {
			title := strings.TrimSpace(it.Questions[0].Text)
			if title == "" {
				title = strings.TrimSpace(it.Text)
			}
			return it.ID, strings.Join(strings.Fields(title), " "), true
		}
	}
	return "", "", false
}

func shorten(s string) string {
	r := []rune(s)
	if len(r) <= maxDetail {
		return s
	}
	return string(r[:maxDetail]) + "…"
}

// Waiting counts the actions waiting for the user, in every session.
func Waiting(sessions []agent.Snapshot) int {
	n := 0
	for _, s := range sessions {
		n += len(s.Approvals)
	}
	return n
}
