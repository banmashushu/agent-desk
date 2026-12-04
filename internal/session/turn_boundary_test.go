package session

import (
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// turnSeen records what OnTurnFinished and OnTurnEnded were told.
type turnSeen struct {
	mu       sync.Mutex
	finished []agent.Snapshot
	ended    []agent.Snapshot
}

func (s *turnSeen) options(o *Options) {
	o.OnTurnFinished = func(snap agent.Snapshot) {
		s.mu.Lock()
		s.finished = append(s.finished, snap)
		s.mu.Unlock()
	}
	o.OnTurnEnded = func(snap agent.Snapshot) {
		s.mu.Lock()
		s.ended = append(s.ended, snap)
		s.mu.Unlock()
	}
}

func (s *turnSeen) counts() (finished, ended int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.finished), len(s.ended)
}

func (s *turnSeen) lastFinished() agent.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finished[len(s.finished)-1]
}

func lastUserText(s agent.Snapshot) string {
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemUser {
			return s.Items[i].Text
		}
	}
	return ""
}

// A Claude turn ends with a follow-up queued behind it: OnTurnFinished sees
// the finished turn, once, before the follow-up reaches the agent; the
// session is not idle, so OnTurnEnded (a parent's result, a workflow's
// idle) is not told until the follow-up's turn ends.
func TestATurnEndingIntoAQueuedFollowUpIsToldFirst(t *testing.T) {
	seen := &turnSeen{}
	claudeDrv := newFakeDriver()
	h := newHarnessWith(t, func(o *Options) { o.Drivers[agent.Claude] = claudeDrv; seen.options(o) })
	id := h.spec(Spec{Provider: agent.Claude, Permission: agent.PermissionAsk})
	if err := h.m.Send(id, "first ask"); err != nil {
		t.Fatal(err)
	}
	side := nextStarted(t, claudeDrv)
	if got := recv(t, side); got != "first ask" {
		t.Fatalf("sent %q", got)
	}
	side.emit(agent.ItemCompleted{Item: agent.Item{ID: "r1", Kind: agent.ItemAgent, Text: "first answer"}})
	if err := h.m.Send(id, "follow up"); err != nil {
		t.Fatal(err)
	}
	h.session(id, func(s agent.Snapshot) bool { return len(s.Queued) == 1 })
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	if got := recv(t, side); got != "follow up" {
		t.Fatalf("sent %q", got)
	}
	// Told synchronously before the follow-up was handed on.
	if f, e := seen.counts(); f != 1 || e != 0 {
		t.Fatalf("finished/ended = %d/%d", f, e)
	}
	snap := seen.lastFinished()
	if lastUserText(snap) != "first ask" || snap.Status.Busy() {
		t.Fatalf("finished snapshot: last user %q, status %v", lastUserText(snap), snap.Status)
	}
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	waitUntil(t, func() bool { f, e := seen.counts(); return f == 2 && e == 1 })
	if lastUserText(seen.lastFinished()) != "follow up" {
		t.Fatalf("second finished snapshot = %q", lastUserText(seen.lastFinished()))
	}
}

// A plain turn is told once to each hook; another session's running turn is
// told nothing.
func TestAPlainTurnIsToldOnceAndOnlyForItsSession(t *testing.T) {
	seen := &turnSeen{}
	h := newHarnessWith(t, seen.options)
	busy := h.newSession()
	other := h.sendAndStart(busy, "long job")
	other.emit(agent.TurnStarted{TurnID: "t1"})
	id := h.newSession()
	side := h.sendAndStart(id, "short job")
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	waitUntil(t, func() bool { f, e := seen.counts(); return f == 1 && e == 1 })
	if s := seen.lastFinished(); s.ID != id {
		t.Fatalf("told about %q", s.ID)
	}
	if s := h.session(busy, func(agent.Snapshot) bool { return true }); !s.Status.Busy() {
		t.Fatalf("the other session = %v", s.Status)
	}
}

func knowledge(o *Options) {
	o.PromptContext = func(string, string, []string) string { return "KNOWLEDGE" }
}

// "/compact" on a fresh Claude or Antigravity session goes byte for byte,
// and the project's knowledge goes with the first real message after it,
// files and all; also after a restart between them. Later messages get none.
func TestACompactCommandLeavesTheKnowledgeForTheFirstMessage(t *testing.T) {
	for _, restart := range []bool{false, true} {
		for _, p := range []agent.Provider{agent.Claude, agent.Antigravity} {
			name := string(p)
			if restart {
				name += "/restart"
			}
			t.Run(name, func(t *testing.T) {
				drv := newFakeDriver()
				h := newHarnessWith(t, func(o *Options) { o.Drivers[p] = drv; knowledge(o) })
				id := h.spec(Spec{Provider: p, Permission: agent.PermissionAsk})
				if err := h.m.Compact(id); err != nil {
					t.Fatal(err)
				}
				side := nextStarted(t, drv)
				if got := recv(t, side); got != "/compact" {
					t.Fatalf("compact sent %q", got)
				}
				side.emit(agent.TurnEnded{Status: agent.StatusDone})
				h.session(id, status(agent.StatusDone))
				if restart {
					h.m.Close()
					h.open()
					h.session(id, func(agent.Snapshot) bool { return true })
				}
				if err := h.m.SendFiles(id, "do the task", []string{"/tmp/spec.md"}); err != nil {
					t.Fatal(err)
				}
				if restart {
					side = nextStarted(t, drv)
				}
				if got := recv(t, side); got != "KNOWLEDGE\n\ndo the task [/tmp/spec.md]" {
					t.Fatalf("first message sent %q", got)
				}
				side.emit(agent.TurnEnded{Status: agent.StatusDone})
				h.session(id, status(agent.StatusDone))
				if err := h.m.Send(id, "and more"); err != nil {
					t.Fatal(err)
				}
				if got := recv(t, side); got != "and more" {
					t.Fatalf("second message sent %q", got)
				}
				s := h.session(id, func(agent.Snapshot) bool { return true })
				for _, it := range s.Items {
					if strings.Contains(it.Text, "KNOWLEDGE") {
						t.Fatalf("the knowledge reached the transcript: %+v", it)
					}
				}
			})
		}
	}
}

// Not a session's first message: "/compact" goes as it is, and nothing gets
// the knowledge any more.
func TestACompactCommandLaterInASessionGoesAsItIs(t *testing.T) {
	drv := newFakeDriver()
	h := newHarnessWith(t, func(o *Options) { o.Drivers[agent.Claude] = drv; knowledge(o) })
	id := h.spec(Spec{Provider: agent.Claude, Permission: agent.PermissionAsk})
	if err := h.m.Send(id, "first"); err != nil {
		t.Fatal(err)
	}
	side := nextStarted(t, drv)
	if got := recv(t, side); got != "KNOWLEDGE\n\nfirst" {
		t.Fatalf("first sent %q", got)
	}
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	if err := h.m.Compact(id); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, side); got != "/compact" {
		t.Fatalf("compact sent %q", got)
	}
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	h.session(id, status(agent.StatusDone))
	if err := h.m.Send(id, "next"); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, side); got != "next" {
		t.Fatalf("next sent %q", got)
	}
}

// Compacting a session with messages restored after a restart sends only
// "/compact", as it is; the restored messages keep waiting.
func TestACompactCommandWithRestoredMessagesStillWaitsForTheUser(t *testing.T) {
	drv := newFakeDriver()
	h := newHarnessWith(t, func(o *Options) { o.Drivers[agent.Claude] = drv; knowledge(o) })
	id := restoredAs(t, h, agent.Claude, store.Resend{ID: "r1", Text: "left over", Files: []string{"/tmp/a.txt"}})
	if err := h.m.Compact(id); err != nil {
		t.Fatal(err)
	}
	side := nextStarted(t, drv)
	if got := recv(t, side); got != "/compact" {
		t.Fatalf("compact sent %q", got)
	}
	side.emit(agent.TurnEnded{Status: agent.StatusDone})
	s := h.session(id, status(agent.StatusDone))
	if len(s.Queued) != 1 || s.Queued[0].Text != "left over" || len(s.Queued[0].Files) != 1 {
		t.Fatalf("queued = %+v", s.Queued)
	}
	select {
	case got := <-side.sent:
		t.Fatalf("also sent %q", got)
	case <-time.After(20 * time.Millisecond):
	}
}
