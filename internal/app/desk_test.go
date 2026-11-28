package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/notify"
	"agent-desk/internal/quota"
)

type fakeQuotas struct {
	mu       sync.Mutex
	snaps    []quota.Snapshot
	refresh  chan struct{}
	redeemed chan string
	changes  notify.Notifier
}

func newFakeQuotas() *fakeQuotas {
	return &fakeQuotas{
		snaps:    []quota.Snapshot{{Provider: agent.Codex, Configured: true}},
		refresh:  make(chan struct{}, 4),
		redeemed: make(chan string, 4),
	}
}

func (f *fakeQuotas) Snapshots() []quota.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]quota.Snapshot(nil), f.snaps...)
}

func (f *fakeQuotas) Refresh(ctx context.Context) {
	if _, ok := ctx.Deadline(); !ok {
		panic("refresh without a deadline")
	}
	f.refresh <- struct{}{}
	f.changes.Notify()
}

func (f *fakeQuotas) Redeem(ctx context.Context, id string) error {
	if _, ok := ctx.Deadline(); !ok {
		panic("redeem without a deadline")
	}
	f.redeemed <- id
	return nil
}

func (f *fakeQuotas) Subscribe(fn func()) func() { return f.changes.Subscribe(fn) }

func waitFor[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		var zero T
		return zero
	}
}

func TestDeskCombinesSessionsAndQuotas(t *testing.T) {
	demo := NewDemo(fixedNow)
	q := newFakeQuotas()
	d := NewDesk(demo, q)

	if len(d.Sessions()) != len(demo.Sessions()) {
		t.Fatal("sessions not passed through")
	}
	if got := d.Quotas(); len(got) != 1 || got[0].Provider != agent.Codex {
		t.Fatalf("quotas = %+v", got)
	}
	if err := d.Send(demo.Sessions()[0].ID, "hi"); err != nil {
		t.Fatal(err)
	}
}

func TestDeskQuotaActionsRunInTheBackground(t *testing.T) {
	q := newFakeQuotas()
	d := NewDesk(NewDemo(fixedNow), q)

	d.RefreshQuotas()
	waitFor(t, q.refresh)

	d.RedeemResetCard("credit-1")
	if got := waitFor(t, q.redeemed); got != "credit-1" {
		t.Fatalf("redeemed %q", got)
	}
}

func TestDeskSubscribeCoversBothSources(t *testing.T) {
	demo := NewDemo(fixedNow)
	q := newFakeQuotas()
	d := NewDesk(demo, q)
	calls := make(chan struct{}, 8)
	cancel := d.Subscribe(func() { calls <- struct{}{} })

	_ = demo.Send(demo.Sessions()[0].ID, "x")
	waitFor(t, calls)
	q.changes.Notify()
	waitFor(t, calls)

	cancel()
	q.changes.Notify()
	select {
	case <-calls:
		t.Fatal("called after cancel")
	default:
	}
}

func TestDeskWithoutQuotas(t *testing.T) {
	d := NewDesk(NewDemo(fixedNow), nil)
	if got := d.Quotas(); got != nil {
		t.Fatalf("quotas = %+v", got)
	}
	d.RefreshQuotas()
	d.RedeemResetCard("x")
	d.Subscribe(func() {})()
}

func TestDeskPassesSessionControlsThrough(t *testing.T) {
	demo := NewDemo(fixedNow)
	d := NewDesk(demo, nil)
	id, err := d.NewSession(agent.Claude, "/w", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if got := byID(d.Sessions(), id); got.ID != id || got.Model != "opus" || got.ModelChoice != "opus" {
		t.Fatalf("session = %+v", got)
	}
	if err := d.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	if got := d.Providers(); len(got) != 2 || got[0] != agent.Codex {
		t.Fatalf("providers = %v", got)
	}
	if got := d.Models(agent.Codex); len(got) != 1 || len(got[0].Efforts) != 2 {
		t.Fatalf("models = %+v", got)
	}
	if err := d.SetModel(id, "demo-smart", ""); err != nil {
		t.Fatal(err)
	}
	if got := byID(d.Sessions(), id); got.ModelChoice != "demo-smart" {
		t.Fatalf("session = %+v", got)
	}
	if err := d.SetModel("missing", "x", ""); err == nil {
		t.Fatal("an unknown session is refused")
	}
	if err := d.Respond(id, "x", agent.Deny); err == nil {
		t.Fatal("the demo has no approvals")
	}
}
