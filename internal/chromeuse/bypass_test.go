package chromeuse

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Entry points that could bypass the turn-lifetime and ordering guards.
// Fake bridge, harmless metadata reads and controllable barriers only.

func eventually(t *testing.T, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

// combineHooks runs the gate first, then answers detach_tab with detachErr.
func detachReply(g *gate, detachErr string) func(action, tab string) string {
	return func(action, tab string) string {
		g.hook(action, tab)
		if action == "detach_tab" {
			return detachErr
		}
		return ""
	}
}

// --- 1. undoing a refused attach on an old extension ---------------------

const unknownDetach = "unknown bridge action: detach_tab"

func TestRefusedAttachOnLegacyExtensionFallsBackToDetachAll(t *testing.T) {
	g := newGate("attach_tab", "22", true)
	m, ext, _ := newLoggedManager(t, detachReply(g, unknownDetach))
	old := asyncSelect(m, "task-A", "22")
	g.waitStarted(t)
	m.ReleaseSession("task-A")
	close(g.open)
	if err := recv(t, old); err == nil {
		t.Fatal("old call must fail")
	}
	if !eventually(t, func() bool { return countAction(ext, "detach_all") == 1 }) {
		t.Fatalf("an old extension still shows the debugger: expected the guarded detach_all, got %d", countAction(ext, "detach_all"))
	}
}

func TestRefusedAttachWithSupportedDetachNeedsNoFallback(t *testing.T) {
	g := newGate("attach_tab", "22", true)
	m, ext, _ := newLoggedManager(t, detachReply(g, ""))
	old := asyncSelect(m, "task-A", "22")
	g.waitStarted(t)
	m.ReleaseSession("task-A")
	close(g.open)
	_ = recv(t, old)
	time.Sleep(100 * time.Millisecond)
	if got := ext.callsOf("detach_tab"); len(got) != 1 || got[0] != "22" {
		t.Fatalf("per-tab undo expected, got %v", got)
	}
	if n := countAction(ext, "detach_all"); n != 0 {
		t.Fatalf("no fallback needed, got %d", n)
	}
}

func TestRefusedAttachLegacyFallbackSkippedWhileAnotherTabIsHeld(t *testing.T) {
	g := newGate("attach_tab", "22", true)
	m, ext, _ := newLoggedManager(t, detachReply(g, unknownDetach))
	old := asyncSelect(m, "task-A", "22")
	g.waitStarted(t)
	m.ReleaseSession("task-A")
	selectTabs(t, m, "task-B", "33") // a new holder elsewhere
	close(g.open)
	_ = recv(t, old)
	time.Sleep(150 * time.Millisecond)
	if n := countAction(ext, "detach_all"); n != 0 {
		t.Fatalf("detach_all would cut B's tab 33; sent %d", n)
	}
	if boundTab(m, "task-B") != "33" {
		t.Fatal("B's binding lost")
	}
}

func TestRefusedAttachLegacyFallbackSkippedWhenSameTabReboundNext(t *testing.T) {
	g := newGate("attach_tab", "22", true)
	m, ext, _ := newLoggedManager(t, detachReply(g, unknownDetach))
	old := asyncSelect(m, "task-A", "22")
	g.waitStarted(t)
	m.ReleaseSession("task-A")
	fresh := asyncSelect(m, "task-A", "22") // next turn, waits for the tab lock
	time.Sleep(50 * time.Millisecond)
	close(g.open)
	_ = recv(t, old)
	if err := recv(t, fresh); err != nil {
		t.Fatalf("next turn: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if n := countAction(ext, "detach_all"); n != 0 {
		t.Fatalf("the new owner of 22 must not be cut; detach_all sent %d", n)
	}
	if boundTab(m, "task-A") != "22" {
		t.Fatal("new turn lost tab 22")
	}
}

func TestRefusedAttachUnknownOutcomeNeverEscalates(t *testing.T) {
	g := newGate("attach_tab", "22", true)
	m, ext, _ := newLoggedManager(t, detachReply(g, "context deadline exceeded"))
	old := asyncSelect(m, "task-A", "22")
	g.waitStarted(t)
	m.ReleaseSession("task-A")
	close(g.open)
	_ = recv(t, old)
	time.Sleep(150 * time.Millisecond)
	if n := countAction(ext, "detach_all"); n != 0 {
		t.Fatalf("timeout/transport errors must not detach everything, got %d", n)
	}
}

// --- 2. a late page command vs. the release's detach ----------------------

func indexOf(calls []string, want string) int {
	for i, c := range calls {
		if c == want {
			return i
		}
	}
	return -1
}

func allCalls(ext *fakeExtension) []string {
	ext.mu.Lock()
	defer ext.mu.Unlock()
	return append([]string(nil), ext.calls...)
}

// The old call passed nothing yet when the turn ends and the detach goes
// out; when it resumes, its read must not reach the extension after the
// detach (the real extension would re-attach the tab for it).
func TestLateTabCommandNeverFollowsTheDetach(t *testing.T) {
	m, ext, _ := newLoggedManager(t, nil)
	selectTabs(t, m, "task-A", "11")
	var armed atomic.Bool
	started, resume := make(chan struct{}), make(chan struct{})
	m.beforeTabSend = func(tab string) {
		if tab == "11" && armed.CompareAndSwap(true, false) {
			close(started)
			<-resume
		}
	}
	armed.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := m.PressKey(context.Background(), "task-A", "Enter")
		done <- err
	}()
	<-started
	m.ReleaseSession("task-A")
	if !eventually(t, func() bool { return len(ext.callsOf("detach_tab")) == 1 }) {
		t.Fatal("release never detached 11")
	}
	close(resume)
	if err := recv(t, done); err == nil {
		t.Fatal("the late call must be refused")
	}
	calls := allCalls(ext)
	det := indexOf(calls, "detach_tab:11")
	for _, c := range calls[det+1:] {
		if strings.HasPrefix(c, "cdp_command:11") || c == "attach_tab:11" {
			t.Fatalf("a command for 11 reached the extension after its detach: %v", calls)
		}
	}
}

// A command already written before the release keeps its place: it reaches
// the extension before the detach, and the detach is not held up by its
// pending reply.
func TestCommandWrittenBeforeReleaseKeepsItsPlace(t *testing.T) {
	g := newGate("cdp_command", "11", false)
	m, ext, _ := newLoggedManager(t, g.hook)
	selectTabs(t, m, "task-A", "11")
	g.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := m.PressKey(context.Background(), "task-A", "Enter")
		done <- err
	}()
	g.waitStarted(t) // written; its reply is held back
	m.ReleaseSession("task-A")
	if !eventually(t, func() bool { return len(ext.callsOf("detach_tab")) == 1 }) {
		t.Fatal("the detach must not wait for the pending reply")
	}
	calls := allCalls(ext)
	if c, d := indexOf(calls, "cdp_command:11"), indexOf(calls, "detach_tab:11"); c < 0 || d < c {
		t.Fatalf("legal command must precede the detach: %v", calls)
	}
	close(g.open)
	_ = recv(t, done)
}

// Other tabs are not serialized behind one tab's detach.
func TestOtherTabsRunWhileOneTabDetaches(t *testing.T) {
	bd := newBlockingDetach("11", "")
	m, _, _ := newLoggedManager(t, bd.hook)
	selectTabs(t, m, "task-A", "11")
	m.ReleaseSession("task-A")
	waitStarted(t, bd.started) // detach of 11 in flight, holding 11's lock
	selectTabs(t, m, "task-B", "33")
	if _, err := m.PressKey(context.Background(), "task-B", "Enter"); err != nil {
		t.Fatalf("tab 33 must work while 11 detaches: %v", err)
	}
	close(bd.release)
}

// --- 3. cancel previews are sequenced for every owner ---------------------

func TestCancelSendsSequencedReleaseForIdleOwnerToo(t *testing.T) {
	m, _, log := newLoggedManager(t, nil)
	clk := &fakeClock{}
	m.newTimer = clk.newTimer
	selectTabs(t, m, "task-A", "22")
	clk.fireLive() // A's hold expires: idle, still holding 22
	if m.IsActive() {
		t.Fatal("A should be idle")
	}
	prev := log.last().Seq
	m.handleBridgeDetach("22", "canceled_by_user")
	u := log.last()
	if !u.Released || u.SessionID != "task-A" || u.Seq <= prev {
		t.Fatalf("idle owner needs a sequenced release, got %+v (prev seq %d)", u, prev)
	}
}
