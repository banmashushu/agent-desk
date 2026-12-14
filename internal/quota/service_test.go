package quota

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/claude"
	"agent-desk/internal/codex"
)

func TestRefreshBuildsCodexSnapshot(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("late", 72*time.Hour), credit("soon", 24*time.Hour))}
	svc, _ := newService(t, cx, nil)

	svc.Refresh(ctxT(t))

	snap := snapshotOf(t, svc, agent.Codex)
	if !snap.Available || snap.Failed || snap.Plan != "self_serve_business_prolite" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap.Windows) != 1 || snap.Windows[0].Kind != Weekly || snap.Windows[0].UsedPercent != 55 {
		t.Fatalf("windows = %+v", snap.Windows)
	}
	if !snap.Windows[0].ResetsAt.Equal(now0.Add(54 * time.Hour)) {
		t.Fatalf("resets at %v", snap.Windows[0].ResetsAt)
	}
	if len(snap.Cards) != 2 || snap.Cards[0].ID != "soon" || snap.Cards[1].ID != "late" {
		t.Fatalf("cards not sorted by expiry: %+v", snap.Cards)
	}
	if !snap.UpdatedAt.Equal(now0) {
		t.Fatalf("updated at %v", snap.UpdatedAt)
	}
}

func TestRefreshHidesRedeemedCredits(t *testing.T) {
	used := credit("used", time.Hour)
	used.Status = codex.CreditRedeemed
	cx := &fakeCodex{limits: codexLimits(used, credit("free", time.Hour))}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))
	if cards := snapshotOf(t, svc, agent.Codex).Cards; len(cards) != 1 || cards[0].ID != "free" {
		t.Fatalf("cards = %+v", cards)
	}
}

func TestRefreshFailureKeepsTheLastData(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("a", time.Hour))}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))
	cx.mu.Lock()
	cx.readErr = errOffline
	cx.mu.Unlock()

	svc.Refresh(ctxT(t))

	snap := snapshotOf(t, svc, agent.Codex)
	if !snap.Failed || !snap.Available || len(snap.Cards) != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestClaudeSource(t *testing.T) {
	cl := fakeClaude{snap: Snapshot{Plan: "Team", Windows: []Window{{Kind: FiveHour, UsedPercent: 52}}}}
	svc, _ := newService(t, nil, cl)
	svc.Refresh(ctxT(t))
	snap := snapshotOf(t, svc, agent.Claude)
	if !snap.Available || snap.Plan != "Team" || len(snap.Windows) != 1 || snap.Provider != agent.Claude {
		t.Fatalf("snapshot = %+v", snap)
	}

	failing, _ := newService(t, nil, fakeClaude{err: errOffline})
	failing.Refresh(ctxT(t))
	if snap := snapshotOf(t, failing, agent.Claude); !snap.Failed || snap.Available {
		t.Fatalf("failed snapshot = %+v", snap)
	}
}

func TestWithoutSourcesBothAreUnavailable(t *testing.T) {
	svc, _ := newService(t, nil, nil)
	svc.Refresh(ctxT(t))
	snaps := svc.Snapshots()
	if len(snaps) != 2 || snaps[0].Provider != agent.Codex || snaps[1].Provider != agent.Claude {
		t.Fatalf("snapshots = %+v", snaps)
	}
	for _, s := range snaps {
		if s.Available || s.Configured {
			t.Fatalf("%s: %+v", s.Provider, s)
		}
	}
}

func TestApplyCodexUpdateKeepsCards(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("a", time.Hour))}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))
	calls := 0
	svc.Subscribe(func() { calls++ })

	svc.ApplyCodexUpdate(codex.Snapshot{
		PlanType: "plus",
		Primary:  &codex.Window{UsedPercent: 20, WindowDurationMins: 300, ResetsAt: now0.Unix()},
	})

	snap := snapshotOf(t, svc, agent.Codex)
	// The update names only the five-hour window; the weekly one stays.
	if len(snap.Windows) != 2 || snap.Windows[0].Kind != Weekly || snap.Windows[1].Kind != FiveHour || snap.Windows[1].UsedPercent != 20 {
		t.Fatalf("windows = %+v", snap.Windows)
	}
	if len(snap.Cards) != 1 || snap.Plan != "plus" || calls != 1 {
		t.Fatalf("snapshot = %+v, calls = %d", snap, calls)
	}
}

func TestSubscribeAndCancel(t *testing.T) {
	svc, _ := newService(t, &fakeCodex{limits: codexLimits()}, nil)
	calls := 0
	cancel := svc.Subscribe(func() { calls++ })
	svc.Refresh(ctxT(t))
	cancel()
	svc.Refresh(ctxT(t))
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestSnapshotsAreCopies(t *testing.T) {
	svc, _ := newService(t, &fakeCodex{limits: codexLimits(credit("a", time.Hour))}, nil)
	svc.Refresh(ctxT(t))
	held := snapshotOf(t, svc, agent.Codex)
	held.Cards[0].ID = "tampered"
	if snapshotOf(t, svc, agent.Codex).Cards[0].ID != "a" {
		t.Fatal("a caller changed the service's cards")
	}
}

func TestRefreshHonorsCancelledContext(t *testing.T) {
	svc, _ := newService(t, &fakeCodex{limits: codexLimits()}, fakeClaude{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.Refresh(ctx) // must not hang or panic
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("context not cancelled")
	}
}

func TestApplyClaudeUpdateShowsTheSessionWindows(t *testing.T) {
	svc, _ := newService(t, nil, nil)
	calls := 0
	svc.Subscribe(func() { calls++ })
	reset := time.Unix(1795781400, 0)
	svc.ApplyClaudeUpdate(claude.RateLimits{
		FiveHour: &claude.Window{Utilization: 0.52, ResetsAt: reset},
		SevenDay: &claude.Window{Utilization: 0.3},
	})
	got := svc.Snapshots()[1]
	if !got.Configured || !got.Available || len(got.Windows) != 2 || calls != 1 {
		t.Fatalf("claude = %+v (calls %d)", got, calls)
	}
	five, week := got.Windows[0], got.Windows[1]
	if five.Kind != FiveHour || five.UsedPercent != 52 || !five.ResetsAt.Equal(reset) || week.Kind != Weekly || week.UsedPercent != 30 {
		t.Fatalf("windows = %+v", got.Windows)
	}
	// A later event with one window keeps the other.
	svc.ApplyClaudeUpdate(claude.RateLimits{FiveHour: &claude.Window{Utilization: 0.6}})
	if w := svc.Snapshots()[1].Windows; len(w) != 2 || w[0].UsedPercent != 60 || w[1].UsedPercent != 30 {
		t.Fatalf("merged = %+v", w)
	}
	svc.ApplyClaudeUpdate(claude.RateLimits{})
	if calls != 2 {
		t.Fatalf("an empty event changes nothing: calls = %d", calls)
	}
}

func TestClaudeWindowsClampsUsedPercent(t *testing.T) {
	got := claudeWindows(claude.RateLimits{
		FiveHour: &claude.Window{Utilization: -0.25},
		SevenDay: &claude.Window{Utilization: 1.42},
	})
	if len(got) != 2 || got[0].UsedPercent != 0 || got[1].UsedPercent != 100 {
		t.Fatalf("clamped = %+v, want [0, 100]", got)
	}

	special := claudeWindows(claude.RateLimits{
		FiveHour: &claude.Window{Utilization: math.NaN()},
		SevenDay: &claude.Window{Utilization: math.Inf(1)},
	})
	if len(special) != 2 || special[0].UsedPercent != 0 || special[1].UsedPercent != 100 {
		t.Fatalf("special clamped = %+v, want [0, 100]", special)
	}

	normal := claudeWindows(claude.RateLimits{
		FiveHour: &claude.Window{Utilization: 0.5234},
		SevenDay: &claude.Window{Utilization: math.Inf(-1)},
	})
	if len(normal) != 2 || normal[0].UsedPercent != 52.34 || normal[1].UsedPercent != 0 {
		t.Fatalf("normal/neg-inf = %+v, want [52.34, 0]", normal)
	}
}
