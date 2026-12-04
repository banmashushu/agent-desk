package chromeuse

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// Synthetic bridge (net.Pipe + fake extension) and fake CDP peer only: no
// port, browser, tab or extension is touched.

// waitCalls waits until the fake extension recorded want calls of action,
// then lets stray async calls settle and returns everything recorded.
func waitCalls(t *testing.T, ext *fakeExtension, action string, want int) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for len(ext.callsOf(action)) < want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	got := ext.callsOf(action)
	sort.Strings(got)
	return got
}

func selectTabs(t *testing.T, m *Manager, sid string, tabs ...string) {
	t.Helper()
	for _, tab := range tabs {
		if _, err := m.SelectTab(context.Background(), sid, tab); err != nil {
			t.Fatalf("SelectTab(%s, %s): %v", sid, tab, err)
		}
	}
}

func TestReleaseDetachesEveryTabTheSessionSelected(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtension(t, m, nil)
	selectTabs(t, m, "task-A", "11", "22") // one turn, two SelectTab calls
	m.ReleaseSession("task-A")
	if got := waitCalls(t, ext, "detach_tab", 2); strings.Join(got, ",") != "11,22" {
		t.Fatalf("release must detach both tabs the turn attached, got %v", got)
	}
	if b := m.BoundSessions(); len(b) != 0 {
		t.Fatalf("no binding may remain, got %v", b)
	}
	// A repeated (late) release is a no-op.
	m.ReleaseSession("task-A")
	if got := waitCalls(t, ext, "detach_tab", 2); len(got) != 2 {
		t.Fatalf("late release must not detach again, got %v", got)
	}
}

func TestReleaseKeepsTabsOtherSessionsHold(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtension(t, m, nil)
	selectTabs(t, m, "task-A", "11", "22")
	selectTabs(t, m, "task-B", "11") // B now drives tab 11 too

	m.ReleaseSession("task-A")
	if got := waitCalls(t, ext, "detach_tab", 1); strings.Join(got, ",") != "22" {
		t.Fatalf("only A's unshared tab 22 may be detached, got %v", got)
	}
	m.mu.Lock()
	idx := m.byBridgeTab["11"]
	bState := m.sessions["task-B"]
	m.mu.Unlock()
	if idx == nil || idx != bState {
		t.Fatalf("tab 11's event index must now point at B's binding")
	}
	m.ReleaseSession("task-B")
	if got := waitCalls(t, ext, "detach_tab", 2); strings.Join(got, ",") != "11,22" {
		t.Fatalf("B's release must finally detach 11, got %v", got)
	}
}

func TestReleaseKeepsTabAnotherSessionSelectedEarlierInItsTurn(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtension(t, m, nil)
	selectTabs(t, m, "task-B", "11", "33") // B moved on from 11, still unreleased
	selectTabs(t, m, "task-A", "11", "22")

	m.ReleaseSession("task-A")
	if got := waitCalls(t, ext, "detach_tab", 1); strings.Join(got, ",") != "22" {
		t.Fatalf("11 is still held by B's unreleased turn; got %v", got)
	}
	m.ReleaseSession("task-B")
	if got := waitCalls(t, ext, "detach_tab", 3); strings.Join(got, ",") != "11,22,33" {
		t.Fatalf("B's release must detach 11 and 33, got %v", got)
	}
}

func TestReleaseSkipsTabChromeAlreadyDetached(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtension(t, m, nil)
	selectTabs(t, m, "task-A", "11", "22")
	m.handleBridgeDetach("11", "target_closed") // tab 11 closed by the user
	if b := m.BoundSessions(); len(b) != 1 || b[0] != "task-A" {
		t.Fatalf("A still holds 22, got %v", b)
	}
	m.ReleaseSession("task-A")
	if got := waitCalls(t, ext, "detach_tab", 1); strings.Join(got, ",") != "22" {
		t.Fatalf("only the still-attached tab 22 may be detached, got %v", got)
	}
}

// --- CDP rebinding -------------------------------------------------------

type fakeCDPPeer struct {
	mu       sync.Mutex
	detached []string
}

func (f *fakeCDPPeer) detachedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.detached...)
	sort.Strings(out)
	return out
}

// attachFakeCDP installs a fake CDP browser connection that answers every
// call with an empty result and records Target.detachFromTarget.
func attachFakeCDP(t *testing.T, m *Manager) *fakeCDPPeer {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	conn := &cdpConn{conn: client, br: bufio.NewReader(client), pending: map[int64]chan cdpResponse{}, done: make(chan struct{})}
	go conn.readLoop()
	f := &fakeCDPPeer{}
	go func() {
		br := bufio.NewReader(server)
		for {
			payload, err := readMaskedFrameForTest(br)
			if err != nil {
				return
			}
			var req struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
				Params struct {
					SessionID string `json:"sessionId"`
				} `json:"params"`
			}
			if json.Unmarshal(payload, &req) != nil || req.ID == 0 {
				continue
			}
			if req.Method == "Target.detachFromTarget" {
				f.mu.Lock()
				f.detached = append(f.detached, req.Params.SessionID)
				f.mu.Unlock()
			}
			b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
			if writeClientFrameForTest(server, b) != nil {
				return
			}
		}
	}()
	m.mu.Lock()
	m.conn = conn
	m.mu.Unlock()
	return f
}

func readMaskedFrameForTest(br *bufio.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return nil, err
	}
	n := uint64(hdr[1] & 0x7F)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return nil, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return nil, err
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	masked := hdr[1]&0x80 != 0
	if masked {
		if _, err := io.ReadFull(br, mask[:]); err != nil {
			return nil, err
		}
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(br, payload); err != nil {
		return nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return payload, nil
}

// bindCDPForTest registers a CDP binding the way attachTarget does after a
// successful Target.attachToTarget.
func bindCDPForTest(m *Manager, sid, target, cdpSID string) {
	st := &tabState{targetID: target, cdpSessionID: cdpSID, refs: map[string]int{}}
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev := m.sessions[sid]; prev != nil {
		delete(m.sessions, sid)
		m.unindexLocked(sid, prev)
	}
	m.sessions[sid] = st
	m.byCDP[cdpSID] = st
	m.recordBindingLocked(sid, st)
}

func TestReleaseDetachesEveryCDPSessionOfTheTurn(t *testing.T) {
	m := newFixtureManager(t)
	cdp := attachFakeCDP(t, m)
	bindCDPForTest(m, "task-A", "T1", "cdp-a1")
	bindCDPForTest(m, "task-A", "T2", "cdp-a2") // rebound in the same turn
	bindCDPForTest(m, "task-B", "T1", "cdp-b1") // B on the same target, own CDP session

	m.ReleaseSession("task-A")
	deadline := time.Now().Add(3 * time.Second)
	for len(cdp.detachedIDs()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if got := strings.Join(cdp.detachedIDs(), ","); got != "cdp-a1,cdp-a2" {
		t.Fatalf("both of A's CDP sessions (and not B's) must detach, got %s", got)
	}
	m.mu.Lock()
	_, bIndexed := m.byCDP["cdp-b1"]
	m.mu.Unlock()
	if !bIndexed {
		t.Fatalf("B's CDP session must stay indexed")
	}
}

// --- E2: focus the preview owner's tab --------------------------------------

func TestFocusSessionTabTargetsOwnerNotLastActive(t *testing.T) {
	m := newFixtureManager(t)
	ext := attachFakeExtension(t, m, nil)
	selectTabs(t, m, "task-A", "11")
	selectTabs(t, m, "task-B", "22") // B acted last
	ctx := context.Background()

	if err := m.FocusSessionTab(ctx, "task-A"); err != nil {
		t.Fatalf("focus A: %v", err)
	}
	if got := ext.callsOf("focus_tab"); len(got) != 1 || got[0] != "11" {
		t.Fatalf("A's preview must focus tab 11, got %v", got)
	}
	// Invalid owners never fall back to another session's tab.
	for _, sid := range []string{"", "task-unknown"} {
		if err := m.FocusSessionTab(ctx, sid); err == nil {
			t.Fatalf("focus %q must fail", sid)
		}
	}
	m.ReleaseSession("task-A")
	if err := m.FocusSessionTab(ctx, "task-A"); err == nil {
		t.Fatalf("released session must not focus anything")
	}
	if got := ext.callsOf("focus_tab"); len(got) != 1 {
		t.Fatalf("no extra focus after invalid requests, got %v", got)
	}
	// Shared target: B's preview focuses the tab B holds even if A held it too.
	selectTabs(t, m, "task-A", "22")
	if err := m.FocusSessionTab(ctx, "task-B"); err != nil {
		t.Fatal(err)
	}
	if got := ext.callsOf("focus_tab"); len(got) != 2 || got[1] != "22" {
		t.Fatalf("shared tab focus, got %v", got)
	}
}

// --- E3: releasing one session reports who is still active -----------------

func TestReleaseReportsRemainingActiveSession(t *testing.T) {
	m := newFixtureManager(t)
	attachFakeExtension(t, m, nil)
	var mu sync.Mutex
	var updates []StatusUpdate
	m.SetOnStatus(func(u StatusUpdate) {
		mu.Lock()
		updates = append(updates, u)
		mu.Unlock()
	})
	selectTabs(t, m, "task-A", "11")
	selectTabs(t, m, "task-B", "22") // B is the one actively driving now

	last := func() StatusUpdate {
		mu.Lock()
		defer mu.Unlock()
		return updates[len(updates)-1]
	}
	m.ReleaseSession("task-A")
	u := last()
	if !u.Released || u.SessionID != "task-A" || u.ActiveSession != "task-B" {
		t.Fatalf("A's release must name B as still active, got %+v", u)
	}
	if !m.IsActive() {
		t.Fatalf("B must stay active")
	}
	m.ReleaseSession("task-B")
	u = last()
	if !u.Released || u.SessionID != "task-B" || u.ActiveSession != "" {
		t.Fatalf("last release must report no remaining activity, got %+v", u)
	}
	if m.IsActive() {
		t.Fatalf("nothing should remain active")
	}
}
