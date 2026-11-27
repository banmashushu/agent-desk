package view

import (
	"fmt"
	"strings"
	"sync"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/quota"
)

// fakeCore is an app.Core that records what is sent and can be told to fail.
type fakeCore struct {
	mu        sync.Mutex
	sessions  []agent.Snapshot
	quotas    []quota.Snapshot
	sent      []sentMessage
	redeemed  []string
	refreshes int
	err       error
	next      int
	subs      []func()
}

func (f *fakeCore) Quotas() []quota.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]quota.Snapshot(nil), f.quotas...)
}

func (f *fakeCore) RefreshQuotas() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshes++
}

func (f *fakeCore) RedeemResetCard(creditID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.redeemed = append(f.redeemed, creditID)
}

// setQuotas swaps the quota, as the engine does, and notifies.
func (f *fakeCore) setQuotas(q []quota.Snapshot) {
	f.mu.Lock()
	f.quotas = q
	f.mu.Unlock()
	f.changed()
}

func (f *fakeCore) redeemCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.redeemed...)
}

type sentMessage struct{ sessionID, text string }

func newFakeCore() *fakeCore {
	live := agent.Item{ID: "5", Kind: agent.ItemAgent, Text: "Looking at the export code"}
	return &fakeCore{sessions: []agent.Snapshot{
		{
			ID: "s-claude", Title: "Claude task", Provider: agent.Claude, Status: agent.StatusDone,
			Items: []agent.Item{
				{ID: "1", Kind: agent.ItemUser, Text: "Refactor the login flow"},
				{ID: "2", Kind: agent.ItemTool, Title: "go test ./...", Text: "ok"},
				{ID: "3", Kind: agent.ItemAgent, Text: "Refactored and tested."},
			},
		},
		{
			ID: "s-codex", Title: "Codex task", Provider: agent.Codex, Status: agent.StatusWorking,
			Items: []agent.Item{{ID: "4", Kind: agent.ItemUser, Text: "Fix the CSV export"}},
			Live:  &live,
		},
	}}
}

func (f *fakeCore) Sessions() []agent.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.Snapshot(nil), f.sessions...)
}

func (f *fakeCore) Send(sessionID, text string) error {
	f.mu.Lock()
	if f.err != nil {
		f.mu.Unlock()
		return f.err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		f.mu.Unlock()
		return app.ErrEmptyMessage
	}
	f.sent = append(f.sent, sentMessage{sessionID, text})
	f.next++
	for i, s := range f.sessions {
		if s.ID == sessionID {
			f.sessions[i] = s.WithItem(agent.Item{ID: fmt.Sprintf("sent-%d", f.next), Kind: agent.ItemUser, Text: text})
		}
	}
	f.mu.Unlock()
	f.changed()
	return nil
}

func (f *fakeCore) Subscribe(fn func()) (cancel func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs = append(f.subs, fn)
	i := len(f.subs) - 1
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.subs[i] = nil
	}
}

// replace swaps the sessions, as the engine does, and notifies.
func (f *fakeCore) replace(sessions []agent.Snapshot) {
	f.mu.Lock()
	f.sessions = sessions
	f.mu.Unlock()
	f.changed()
}

func (f *fakeCore) changed() {
	f.mu.Lock()
	subs := append([]func(){}, f.subs...)
	f.mu.Unlock()
	for _, fn := range subs {
		if fn != nil {
			fn()
		}
	}
}

func (f *fakeCore) sentMessages() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMessage(nil), f.sent...)
}
