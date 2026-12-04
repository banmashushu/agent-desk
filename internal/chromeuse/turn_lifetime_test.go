package chromeuse

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Late results of calls whose turn already ended. Fake bridge only.

// gate blocks the first matching request until opened.
type gate struct {
	action, tab string
	armed       atomic.Bool
	started     chan struct{}
	open        chan struct{}
	once        sync.Once
}

func newGate(action, tab string, armed bool) *gate {
	g := &gate{action: action, tab: tab, started: make(chan struct{}), open: make(chan struct{})}
	g.armed.Store(armed)
	return g
}

func (g *gate) hook(action, tab string) string {
	if action == g.action && tab == g.tab && g.armed.CompareAndSwap(true, false) {
		g.once.Do(func() { close(g.started) })
		<-g.open
	}
	return ""
}

func (g *gate) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-g.started:
	case <-time.After(3 * time.Second):
		t.Fatal("gated request never arrived")
	}
}

func asyncSelect(m *Manager, sid, tab string) chan error {
	ch := make(chan error, 1)
	go func() {
		_, err := m.SelectTab(context.Background(), sid, tab)
		ch <- err
	}()
	return ch
}

func recv(t *testing.T, ch chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("call never returned")
		return nil
	}
}

// activeAfter reports whether any Active update for sid was emitted after
// the first n updates.
func activeAfter(l *statusLog, n int, sid string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, u := range l.us[n:] {
		if u.Active && u.SessionID == sid {
			return true
		}
	}
	return false
}

func logLen(l *statusLog) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.us)
}

func tabCalls(ext *fakeExtension, tab string) []string {
	ext.mu.Lock()
	defer ext.mu.Unlock()
	var out []string
	for _, c := range ext.calls {
		if c == "attach_tab:"+tab || c == "detach_tab:"+tab {
			out = append(out, c)
		}
	}
	return out
}

func newLoggedManager(t *testing.T, hook func(action, tab string) string) (*Manager, *fakeExtension, *statusLog) {
	m := newFixtureManager(t)
	ext := attachFakeExtensionFn(t, m, hook)
	log := &statusLog{}
	m.SetOnStatus(log.add)
	return m, ext, log
}

// SelectTab waits for the extension's attach confirmation; the turn ends
// meanwhile. The late confirmation must not register a ghost binding, show
// activity or publish a preview; the attach that did happen is undone.
func TestTurnEndDuringPendingSelectTabLeavesNoGhost(t *testing.T) {
	g := newGate("attach_tab", "22", true)
	m, ext, log := newLoggedManager(t, g.hook)
	done := asyncSelect(m, "task-A", "22")
	g.waitStarted(t)
	m.ReleaseSession("task-A")
	mark := logLen(log)
	close(g.open)
	if err := recv(t, done); err == nil {
		t.Fatal("the old call must fail: its turn ended")
	}
	if boundTab(m, "task-A") != "" || len(m.BoundSessions()) != 0 {
		t.Fatalf("ghost binding: %v", m.BoundSessions())
	}
	m.mu.Lock()
	_, indexed := m.byBridgeTab["22"]
	m.mu.Unlock()
	if indexed {
		t.Fatal("tab 22 must not be indexed")
	}
	if m.IsActive() || activeAfter(log, mark, "task-A") {
		t.Fatal("a late result must not light the indicator or publish a frame")
	}
	if got := ext.callsOf("cdp_command"); len(got) != 0 {
		t.Fatalf("no metadata/preview calls for the ended turn, got %v", got)
	}
	if got := tabCalls(ext, "22"); len(got) != 2 || got[1] != "detach_tab:22" {
		t.Fatalf("the completed attach must be undone, got %v", got)
	}
}

// Control: the same session's next turn binds another tab while the old
// call is still pending; the old call's late confirmation leaves it alone.
func TestNewTurnSameIDKeepsItsBindingWhileOldCallReturnsLate(t *testing.T) {
	g := newGate("attach_tab", "22", true)
	m, ext, log := newLoggedManager(t, g.hook)
	old := asyncSelect(m, "task-A", "22")
	g.waitStarted(t)
	m.ReleaseSession("task-A")
	selectTabs(t, m, "task-A", "44") // next turn
	mark := logLen(log)
	close(g.open)
	if err := recv(t, old); err == nil {
		t.Fatal("old call must fail")
	}
	if boundTab(m, "task-A") != "44" {
		t.Fatalf("new turn's binding lost, bound %q", boundTab(m, "task-A"))
	}
	if !m.IsActive() {
		t.Fatal("the new turn is active")
	}
	if activeAfter(log, mark, "task-A") {
		t.Fatal("the old call must not publish after the new turn's frame")
	}
	if got := ext.callsOf("detach_tab"); len(got) != 1 || got[0] != "22" {
		t.Fatalf("only the old turn's tab 22 is undone, got %v", got)
	}
}

// The next turn re-binds the very tab the old call is attaching: attach and
// undo are ordered, so the new owner ends attached and registered.
func TestNewTurnRebindingSameTabWinsOverLateOldAttach(t *testing.T) {
	g := newGate("attach_tab", "22", true)
	m, ext, _ := newLoggedManager(t, g.hook)
	old := asyncSelect(m, "task-A", "22")
	g.waitStarted(t)
	m.ReleaseSession("task-A")
	fresh := asyncSelect(m, "task-A", "22") // waits for the tab lock
	time.Sleep(50 * time.Millisecond)
	close(g.open)
	if err := recv(t, old); err == nil {
		t.Fatal("old call must fail")
	}
	if err := recv(t, fresh); err != nil {
		t.Fatalf("new turn: %v", err)
	}
	if boundTab(m, "task-A") != "22" {
		t.Fatal("new turn must own tab 22")
	}
	got := tabCalls(ext, "22")
	if len(got) != 3 || got[0] != "attach_tab:22" || got[1] != "detach_tab:22" || got[2] != "attach_tab:22" {
		t.Fatalf("expected old attach, its undo, then the new attach; got %v", got)
	}
}

// A slow call on an existing binding returns after the turn ended: it must
// not re-light the indicator, publish a preview or re-register anything.
func TestSlowCallReturningAfterTurnEndStaysDark(t *testing.T) {
	g := newGate("cdp_command", "11", false)
	m, lastExt, log := newLoggedManager(t, g.hook)
	selectTabs(t, m, "task-A", "11")
	ext := lastExt
	before := len(ext.callsOf("cdp_command"))
	g.armed.Store(true) // block the next call on tab 11
	done := make(chan error, 1)
	go func() {
		_, err := m.PressKey(context.Background(), "task-A", "Enter")
		done <- err
	}()
	g.waitStarted(t)
	m.ReleaseSession("task-A")
	mark := logLen(log)
	close(g.open)
	_ = recv(t, done)
	if m.IsActive() || activeAfter(log, mark, "task-A") {
		t.Fatal("late result re-lit the indicator / published a frame")
	}
	if len(m.BoundSessions()) != 0 {
		t.Fatalf("nothing may be re-registered, got %v", m.BoundSessions())
	}
	// Only the command already in flight reached the browser; the rest of
	// the late call (which would re-attach the tab) was refused.
	if got := len(ext.callsOf("cdp_command")); got != before+1 {
		t.Fatalf("late call kept driving the tab: %d commands after release", got-before-1)
	}
}

// Stop check and op registration are one step: an op cannot slip in
// between an emergency stop and its effect.
func TestStartOpRefusedAtomicallyAfterStop(t *testing.T) {
	m := newFixtureManager(t)
	m.EmergencyStop()
	if _, _, err := m.startOp(context.Background(), "task-A"); err == nil {
		t.Fatal("stopped")
	}
	if m.IsActive() || len(m.BoundSessions()) != 0 {
		t.Fatal("a refused op must leave no activity")
	}
}
