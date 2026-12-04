package chromeuse

import (
	"sort"
	"time"
)

// Per-session Chrome activity.
//
// A session counts as driving Chrome while one of its tool calls is in
// flight (a slow navigation included) or, after its last visible action,
// for chromeHUDHold. The global indicators (m.active / m.activeSession, the
// HUD and the titlebar emergency stop) are derived from all sessions, so one
// session ending never hides another that is still running. Every status
// update carries a monotonic Seq so consumers can drop updates that arrive
// after newer ones; hold timers carry an epoch so a stale timer never ends a
// newer activity.

// stopTimer is the part of *time.Timer the manager needs (fakeable in tests).
type stopTimer interface{ Stop() bool }

func realTimer(d time.Duration, f func()) stopTimer { return time.AfterFunc(d, f) }

type sessionActivity struct {
	inflight int    // tool calls still running
	shown    bool   // a visible action happened and its hold has not expired
	lastAt   uint64 // ordering of the latest begin/visible action
	epoch    uint64 // bumped on every change; stale timers compare it
	timer    stopTimer
}

func (a *sessionActivity) live() bool { return a.inflight > 0 || a.shown }

func (a *sessionActivity) stop() {
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
}

func (m *Manager) nextSeqLocked() uint64 {
	m.seq++
	return m.seq
}

func (m *Manager) activityLocked(sessionID string) *sessionActivity {
	if m.activity == nil {
		m.activity = map[string]*sessionActivity{}
	}
	a := m.activity[sessionID]
	if a == nil {
		a = &sessionActivity{}
		m.activity[sessionID] = a
	}
	return a
}

// bumpSessionGenLocked marks a new use of the session (binding or call), so
// a release decided from an older snapshot can tell it is stale.
func (m *Manager) bumpSessionGenLocked(sessionID string) {
	if m.sessionGen == nil {
		m.sessionGen = map[string]uint64{}
	}
	m.sessionGen[sessionID] = m.nextSeqLocked()
}

// recomputeActiveLocked derives the global indicator from every session:
// active while any session is live, naming the most recent one.
func (m *Manager) recomputeActiveLocked() {
	best := ""
	var bestAt uint64
	for sid, a := range m.activity {
		if !a.live() {
			continue
		}
		if best == "" || a.lastAt > bestAt || (a.lastAt == bestAt && sid < best) {
			best, bestAt = sid, a.lastAt
		}
	}
	m.active = best != ""
	m.activeSession = best
}

// liveSessionsLocked lists sessions currently counted as driving Chrome.
func (m *Manager) liveSessionsLocked() []string {
	var out []string
	for sid, a := range m.activity {
		if a.live() {
			out = append(out, sid)
		}
	}
	sort.Strings(out)
	return out
}

// dropActivityLocked forgets a session's activity (release, cancel, stop).
// It reports whether the session was live.
func (m *Manager) dropActivityLocked(sessionID string) bool {
	a := m.activity[sessionID]
	if a == nil {
		return false
	}
	a.stop()
	delete(m.activity, sessionID)
	m.recomputeActiveLocked()
	return a.live()
}

// armHoldLocked starts the hold timer once nothing of the session is in
// flight; when it fires (and nothing changed meanwhile) the session idles.
func (m *Manager) armHoldLocked(sessionID string, a *sessionActivity) {
	a.stop()
	if a.inflight > 0 || !a.shown {
		return
	}
	ep := a.epoch
	newTimer := m.newTimer
	if newTimer == nil {
		newTimer = realTimer
	}
	a.timer = newTimer(chromeHUDHold, func() { m.expireHold(sessionID, a, ep) })
}

func (m *Manager) expireHold(sessionID string, a *sessionActivity, epoch uint64) {
	m.mu.Lock()
	if m.activity[sessionID] != a || a.epoch != epoch || a.inflight > 0 {
		m.mu.Unlock() // stale timer: the session acted, ended or was dropped since
		return
	}
	a.shown = false
	a.timer = nil
	delete(m.activity, sessionID)
	m.recomputeActiveLocked()
	u := StatusUpdate{Active: false, SessionID: sessionID, ActiveSession: m.activeSession, Seq: m.nextSeqLocked()}
	cb := m.onStatus
	m.mu.Unlock()
	if cb != nil {
		cb(u)
	}
}

// beginOp counts a session's tool call as in flight until the returned
// function runs. A session with a call in flight keeps the global
// indicators on even if it has not shown a frame yet in this turn.
func (m *Manager) beginOp(sessionID string) func() {
	m.mu.Lock()
	a := m.activityLocked(sessionID)
	a.inflight++
	a.epoch++
	a.lastAt = m.nextSeqLocked()
	a.stop()
	m.bumpSessionGenLocked(sessionID)
	m.recomputeActiveLocked()
	m.mu.Unlock()
	done := false
	return func() {
		if done {
			return
		}
		done = true
		m.endOp(sessionID, a)
	}
}

func (m *Manager) endOp(sessionID string, a *sessionActivity) {
	m.mu.Lock()
	if m.activity[sessionID] != a {
		m.mu.Unlock() // released, canceled or stopped meanwhile
		return
	}
	a.inflight--
	a.epoch++
	if a.inflight > 0 {
		m.mu.Unlock()
		return
	}
	if a.shown {
		m.armHoldLocked(sessionID, a)
		m.mu.Unlock()
		return
	}
	// The call never showed anything (failed or read-only): the session is
	// idle now, which may end the global activity.
	delete(m.activity, sessionID)
	m.recomputeActiveLocked()
	u := StatusUpdate{Active: false, SessionID: sessionID, ActiveSession: m.activeSession, Seq: m.nextSeqLocked()}
	cb := m.onStatus
	m.mu.Unlock()
	if cb != nil {
		cb(u)
	}
}

// SessionBinding names a session holding Chrome state and the generation of
// its latest use, for releases decided from a snapshot.
type SessionBinding struct {
	SessionID string
	Gen       uint64
}

// BoundSessionGens is BoundSessions with each session's current generation.
func (m *Manager) BoundSessionGens() []SessionBinding {
	ids := m.BoundSessions()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SessionBinding, 0, len(ids))
	for _, sid := range ids {
		out = append(out, SessionBinding{SessionID: sid, Gen: m.sessionGen[sid]})
	}
	return out
}
