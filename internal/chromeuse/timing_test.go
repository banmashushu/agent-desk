package chromeuse

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// Timing regressions with a controllable fake bridge and a fake clock; no
// browser, tab, port or extension is involved.

// blockingDetach makes detach_tab of one tab wait until released, reporting
// when it started, and optionally fail with errMsg.
type blockingDetach struct {
	tab     string
	started chan struct{}
	release chan struct{}
	errMsg  string // for every detach_tab (blocked or not)
	once    sync.Once
}

func newBlockingDetach(tab, errMsg string) *blockingDetach {
	return &blockingDetach{tab: tab, started: make(chan struct{}), release: make(chan struct{}), errMsg: errMsg}
}

func (b *blockingDetach) hook(action, tab string) string {
	if action != "detach_tab" {
		return ""
	}
	if tab == b.tab {
		b.once.Do(func() { close(b.started) })
		<-b.release
	}
	return b.errMsg
}

func waitStarted(t *testing.T, ch chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("detach never started")
	}
}

func boundTab(m *Manager, sid string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st := m.sessions[sid]; st != nil {
		return st.targetID
	}
	return ""
}

// The old turn used 11 and 22; while detaching 11 is in flight, a new owner
// binds 22 and the session's next turn binds 33. The late part of the old
// release must not detach 22 (or anything else).
func TestStaleReleaseNeverUndoesNewerBindings(t *testing.T) {
	m := newFixtureManager(t)
	bd := newBlockingDetach("11", "")
	ext := attachFakeExtensionFn(t, m, bd.hook)
	selectTabs(t, m, "task-A", "11", "22")

	m.ReleaseSession("task-A") // returns at once; detaching runs behind
	waitStarted(t, bd.started)
	selectTabs(t, m, "task-B", "22") // another owner re-binds 22
	selectTabs(t, m, "task-A", "33") // A's next turn binds a different tab
	close(bd.release)

	got := waitCalls(t, ext, "detach_tab", 1)
	if strings.Join(got, ",") != "11" {
		t.Fatalf("only the unheld 11 may be detached, got %v", got)
	}
	if n := countAction(ext, "detach_all"); n != 0 {
		t.Fatalf("no blanket detach expected, got %d", n)
	}
	if boundTab(m, "task-B") != "22" || boundTab(m, "task-A") != "33" {
		t.Fatalf("new bindings must stay: B=%q A=%q", boundTab(m, "task-B"), boundTab(m, "task-A"))
	}
}

// A same-session next turn re-binding the very tab still queued for detach.
func TestNextTurnRebindingSameTabSurvivesQueuedDetach(t *testing.T) {
	m := newFixtureManager(t)
	bd := newBlockingDetach("11", "")
	ext := attachFakeExtensionFn(t, m, bd.hook)
	selectTabs(t, m, "task-A", "11", "22")
	m.ReleaseSession("task-A")
	waitStarted(t, bd.started)
	selectTabs(t, m, "task-A", "22")
	close(bd.release)
	if got := waitCalls(t, ext, "detach_tab", 1); strings.Join(got, ",") != "11" {
		t.Fatalf("22 is A's again; got %v", got)
	}
	if boundTab(m, "task-A") != "22" {
		t.Fatal("A's new binding of 22 lost")
	}
}

func countAction(ext *fakeExtension, action string) int {
	ext.mu.Lock()
	defer ext.mu.Unlock()
	n := 0
	for _, a := range ext.actions {
		if a == action {
			n++
		}
	}
	return n
}

// An extension without detach_tab: the compatibility detach_all must not run
// while a newer binding exists.
func TestLegacyFallbackSkipsDetachAllWhileSomethingIsBound(t *testing.T) {
	m := newFixtureManager(t)
	bd := newBlockingDetach("11", "unknown bridge action: detach_tab")
	ext := attachFakeExtensionFn(t, m, bd.hook)
	selectTabs(t, m, "task-A", "11", "22")
	m.ReleaseSession("task-A")
	waitStarted(t, bd.started)
	selectTabs(t, m, "task-B", "33")
	close(bd.release)
	waitCalls(t, ext, "detach_tab", 2)
	if n := countAction(ext, "detach_all"); n != 0 {
		t.Fatalf("detach_all would cut B's tab 33; sent %d times", n)
	}
	if boundTab(m, "task-B") != "33" {
		t.Fatal("B's binding lost")
	}
}

// Same extension with nothing bound any more: the fallback still cleans up.
func TestLegacyFallbackDetachesAllWhenNothingIsBound(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtensionFn(t, m, func(action, _ string) string {
		if action == "detach_tab" {
			return "unknown bridge action: detach_tab"
		}
		return ""
	})
	selectTabs(t, m, "task-A", "11")
	m.ReleaseSession("task-A")
	deadline := time.Now().Add(3 * time.Second)
	for countAction(ext, "detach_all") == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := countAction(ext, "detach_all"); n != 1 {
		t.Fatalf("expected one compatibility detach_all, got %d", n)
	}
}

// A failure of unknown outcome (timeout, transport) never escalates.
func TestFailedDetachNeverEscalatesToDetachAll(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtensionFn(t, m, func(action, _ string) string {
		if action == "detach_tab" {
			return "context deadline exceeded"
		}
		return ""
	})
	selectTabs(t, m, "task-A", "11")
	m.ReleaseSession("task-A")
	waitCalls(t, ext, "detach_tab", 1)
	if n := countAction(ext, "detach_all"); n != 0 {
		t.Fatalf("unknown-outcome failure must not detach everything, got %d", n)
	}
}

// Reconciliation decided from an older snapshot must not end a new turn.
func TestConditionalReleaseSkipsSessionUsedAfterSnapshot(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtension(t, m, nil)
	selectTabs(t, m, "task-A", "11")
	snap := m.BoundSessionGens()
	if len(snap) != 1 || snap[0].SessionID != "task-A" {
		t.Fatalf("snapshot %+v", snap)
	}
	selectTabs(t, m, "task-A", "22") // new turn after the snapshot
	if m.ReleaseSessionIfUnchanged("task-A", snap[0].Gen) {
		t.Fatal("stale reconciliation released a newer turn")
	}
	if boundTab(m, "task-A") != "22" {
		t.Fatal("new binding lost")
	}
	// A call without a new binding also counts as newer use.
	snap = m.BoundSessionGens()
	_, done, err := m.startOp(context.Background(), "task-A")
	if err != nil {
		t.Fatal(err)
	}
	done()
	if m.ReleaseSessionIfUnchanged("task-A", snap[0].Gen) {
		t.Fatal("a call after the snapshot must also protect the session")
	}
	// A current snapshot releases normally (closed sessions included).
	snap = m.BoundSessionGens()
	if !m.ReleaseSessionIfUnchanged("task-A", snap[0].Gen) {
		t.Fatal("up-to-date reconciliation must release")
	}
	if got := waitCalls(t, ext, "detach_tab", 2); strings.Join(got, ",") != "11,22" {
		t.Fatalf("release detaches the turn's tabs, got %v", got)
	}
}

// --- E3: global activity from every session --------------------------------

type fakeTimer struct {
	c       *fakeClock
	f       func()
	stopped bool // guarded by c.mu
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := !t.stopped
	t.stopped = true
	return was
}

type fakeClock struct {
	mu     sync.Mutex
	timers []*fakeTimer
}

func (c *fakeClock) newTimer(_ time.Duration, f func()) stopTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, f: f}
	c.timers = append(c.timers, t)
	return t
}

// fireLive fires every armed, unstopped timer (the hold window elapsing).
func (c *fakeClock) fireLive() {
	c.mu.Lock()
	var due []*fakeTimer
	for _, t := range c.timers {
		if !t.stopped {
			t.stopped = true
			due = append(due, t)
		}
	}
	c.mu.Unlock()
	for _, t := range due {
		t.f()
	}
}

// fireAll also fires stopped timers: a timer whose Stop lost the race.
func (c *fakeClock) fireAll() {
	c.mu.Lock()
	all := append([]*fakeTimer(nil), c.timers...)
	c.mu.Unlock()
	for _, t := range all {
		t.f()
	}
}

type statusLog struct {
	mu sync.Mutex
	us []StatusUpdate
}

func (l *statusLog) add(u StatusUpdate) {
	l.mu.Lock()
	l.us = append(l.us, u)
	l.mu.Unlock()
}

func (l *statusLog) last() StatusUpdate {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.us[len(l.us)-1]
}

func newClockManager(t *testing.T) (*Manager, *fakeClock, *statusLog) {
	m := newFixtureManager(t)
	clk := &fakeClock{}
	m.newTimer = clk.newTimer
	log := &statusLog{}
	m.SetOnStatus(log.add)
	return m, clk, log
}

func show(m *Manager, sid string) {
	m.markActive(context.Background(), sid, "act", "fixture", "https://example.invalid/"+sid, true, nil)
}

// B is in a slow navigation; A acts after it and finishes first.
func TestSlowSessionKeepsGlobalActiveWhenLaterSessionFinishes(t *testing.T) {
	m, clk, log := newClockManager(t)
	finishB := m.beginOp("task-B") // B's slow call in flight
	done := m.beginOp("task-A")
	show(m, "task-A")
	done()
	m.ReleaseSession("task-A")
	if u := log.last(); !u.Released || u.SessionID != "task-A" || u.ActiveSession != "task-B" {
		t.Fatalf("A's release must keep B as active, got %+v", u)
	}
	if !m.IsActive() {
		t.Fatal("B still uses Chrome: global must stay active")
	}
	// A's hold expiring later changes nothing either.
	clk.fireAll()
	if !m.IsActive() {
		t.Fatal("stale timers must not end B's activity")
	}
	// B finishes its navigation and shows the result, then its hold expires.
	show(m, "task-B")
	finishB()
	if !m.IsActive() {
		t.Fatal("B is within its hold window")
	}
	clk.fireLive()
	if m.IsActive() {
		t.Fatal("nothing left: global must clear")
	}
	if u := log.last(); u.Active || u.SessionID != "task-B" || u.ActiveSession != "" {
		t.Fatalf("final idle must clear global, got %+v", u)
	}
}

// Opposite order: A acted first, B last; A ends first.
func TestEarlierSessionEndingKeepsLaterActive(t *testing.T) {
	m, clk, log := newClockManager(t)
	show(m, "task-A")
	show(m, "task-B")
	m.ReleaseSession("task-A")
	if u := log.last(); u.ActiveSession != "task-B" || !m.IsActive() {
		t.Fatalf("B must stay active, got %+v", u)
	}
	clk.fireLive() // B's hold expires
	if m.IsActive() || log.last().ActiveSession != "" {
		t.Fatal("global must clear only once B is done")
	}
}

// B's call fails without showing anything: it still ends B's activity.
func TestFailedCallEndsActivityWithoutFrame(t *testing.T) {
	m, _, log := newClockManager(t)
	finishB := m.beginOp("task-B")
	show(m, "task-A")
	m.ReleaseSession("task-A")
	if !m.IsActive() {
		t.Fatal("B in flight")
	}
	finishB()
	if m.IsActive() {
		t.Fatal("B's failed call ended: nothing left")
	}
	if u := log.last(); u.SessionID != "task-B" || u.ActiveSession != "" {
		t.Fatalf("expected B idle clearing global, got %+v", u)
	}
}

// A late timer from an earlier action must not end a newer one.
func TestStaleHoldTimerIgnored(t *testing.T) {
	m, clk, _ := newClockManager(t)
	show(m, "task-A")
	show(m, "task-A") // re-armed; the first timer is stale
	clk.mu.Lock()
	first := clk.timers[0]
	clk.mu.Unlock()
	first.f() // fires despite Stop
	if !m.IsActive() {
		t.Fatal("stale timer ended a newer activity")
	}
}

// Canceling B's tab while A is active: A keeps the global indicators.
func TestCancelOneSessionKeepsOtherActive(t *testing.T) {
	m, _, log := newClockManager(t)
	attachFakeExtension(t, m, nil)
	selectTabs(t, m, "task-B", "22")
	finishA := m.beginOp("task-A")
	m.handleBridgeDetach("22", "canceled_by_user")
	if !m.IsActive() {
		t.Fatal("A is in flight")
	}
	if u := log.last(); u.SessionID != "task-B" || u.ActiveSession != "task-A" {
		t.Fatalf("B's cancel must name A as active, got %+v", u)
	}
	finishA()
	if m.IsActive() {
		t.Fatal("all done")
	}
}

// Updates carry increasing Seq so consumers can drop late ones.
func TestStatusUpdatesAreOrdered(t *testing.T) {
	m, clk, log := newClockManager(t)
	show(m, "task-A")
	show(m, "task-B")
	m.ReleaseSession("task-A")
	clk.fireLive()
	log.mu.Lock()
	defer log.mu.Unlock()
	for i := 1; i < len(log.us); i++ {
		if log.us[i].Seq <= log.us[i-1].Seq {
			t.Fatalf("Seq not increasing at %d: %+v", i, log.us)
		}
	}
}

// The global emergency stop still clears everything.
func TestEmergencyStopClearsAllActivity(t *testing.T) {
	m, _, _ := newClockManager(t)
	finishB := m.beginOp("task-B")
	show(m, "task-A")
	if sid := m.EmergencyStop(); sid != "task-A" {
		t.Fatalf("EmergencyStop returns the most recent session, got %q", sid)
	}
	if m.IsActive() {
		t.Fatal("stop clears activity")
	}
	finishB() // late end of B's call
	if m.IsActive() {
		t.Fatal("a call ending after the stop must not revive activity")
	}
}
