package chromeuse

import (
	"context"
	"strings"
	"sync"
	"time"
)

// Ordering of extension attach/detach per tab.
//
// ReleaseSession decides which tabs nobody holds and detaches them on a
// goroutine. Meanwhile a new turn (or another session) may bind one of those
// tabs again. Attach and detach of one tab therefore run under that tab's
// lock, and the detach re-checks, under the lock and right before sending,
// that still nobody holds the tab: either the new attach registered first
// (the detach is skipped) or the detach completed first (the attach then
// re-attaches). The blanket detach_all fallback for old extensions takes
// attachGate exclusively and re-checks that no bridge binding exists at all,
// so it can never cut a binding made after the release was decided.

const bridgeDetachTimeout = 2 * time.Second

// lockBridgeTarget serializes attach/detach of one tab. It also holds
// attachGate shared so detach_all (exclusive) can exclude them all.
func (m *Manager) lockBridgeTarget(tabID string) func() {
	m.attachGate.RLock()
	v, _ := m.bridgeTargetLocks.LoadOrStore(tabID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return func() {
		mu.Unlock()
		m.attachGate.RUnlock()
	}
}

// bridgeTabHeld reports whether any session holds tabID now or bound it
// earlier in its still-unreleased turn.
func (m *Manager) bridgeTabHeld(tabID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.anyBridgeBindingLocked(func(st *tabState) bool { return st.targetID == tabID })
}

func (m *Manager) anyBridgeBindingLocked(match func(*tabState) bool) bool {
	for _, st := range m.sessions {
		if st.viaBridge && match(st) {
			return true
		}
	}
	for _, owned := range m.history {
		for _, st := range owned {
			if st.viaBridge && match(st) {
				return true
			}
		}
	}
	return false
}

// isUnsupportedBridgeAction recognizes an extension that predates an action
// (as opposed to a timeout or transport failure, whose outcome is unknown).
func isUnsupportedBridgeAction(err error) bool {
	return err != nil && strings.Contains(err.Error(), "unknown bridge action")
}

// detachBridgeTabs detaches tabs a release found unheld, each under its tab
// lock and only if still unheld at that moment.
func (m *Manager) detachBridgeTabs(bc *bridgeConn, tabs []string) {
	unsupported := false
	for _, tabID := range tabs {
		func() {
			unlock := m.lockBridgeTarget(tabID)
			defer unlock()
			if m.bridgeTabHeld(tabID) {
				return // re-bound since the release was decided
			}
			ctx, cancel := context.WithTimeout(context.Background(), bridgeDetachTimeout)
			defer cancel()
			if _, err := bc.Call(ctx, "detach_tab", map[string]any{"tabId": tabID}); isUnsupportedBridgeAction(err) {
				unsupported = true
			}
		}()
	}
	if unsupported {
		m.detachAllIfNoBridgeBinding(bc)
	}
}

// detachAllIfNoBridgeBinding is the compatibility path for an extension
// without detach_tab: it detaches everything, but only while no session
// holds any bridge tab, with every attach excluded until it completes.
func (m *Manager) detachAllIfNoBridgeBinding(bc *bridgeConn) {
	m.attachGate.Lock()
	defer m.attachGate.Unlock()
	m.mu.Lock()
	held := m.anyBridgeBindingLocked(func(*tabState) bool { return true })
	m.mu.Unlock()
	if held {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), bridgeDetachTimeout)
	defer cancel()
	_, _ = bc.Call(ctx, "detach_all", nil)
}
