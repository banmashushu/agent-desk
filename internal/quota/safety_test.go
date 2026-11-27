package quota

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/codex"
	"agent-desk/internal/store"
)

// These tests pin down the ways a reset credit could be used twice, used
// without a recorded key, or have an unknown outcome forgotten.

func TestCountOnlyListDoesNotSettlePending(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc, ledger := newService(t, cx, nil)
	if _, err := ledger.Begin("c1", func() string { return "k1" }); err != nil {
		t.Fatal(err)
	}
	cx.setLimits(codex.RateLimits{ResetCredits: codex.ResetCredits{AvailableCount: 2, Listed: false}})

	svc.Refresh(ctxT(t))

	if r, _ := ledger.Get("c1"); r.State != store.StatePending {
		t.Fatalf("a count-only answer settled the pending use: %+v", r)
	}
}

func TestCappedListDoesNotSettlePending(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c2", time.Hour))}
	cx.limits.ResetCredits.AvailableCount = 3
	svc, ledger := newService(t, cx, nil)
	if _, err := ledger.Begin("c1", func() string { return "k1" }); err != nil {
		t.Fatal(err)
	}

	svc.Refresh(ctxT(t))

	if r, _ := ledger.Get("c1"); r.State != store.StatePending {
		t.Fatalf("a capped list settled the pending use: %+v", r)
	}
}

func TestCountOnlyListKeepsTheLastKnownCards(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))
	cx.setLimits(codex.RateLimits{ResetCredits: codex.ResetCredits{AvailableCount: 1}})

	svc.Refresh(ctxT(t))

	if cards := snapshotOf(t, svc, agent.Codex).Cards; len(cards) != 1 || cards[0].ID != "c1" {
		t.Fatalf("cards = %+v", cards)
	}
}

func TestUsedCardDisappearsAtOnceEvenIfTheServerStillListsIt(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))

	if err := svc.Redeem(ctxT(t), "c1"); err != nil {
		t.Fatal(err)
	}

	if cards := snapshotOf(t, svc, agent.Codex).Cards; len(cards) != 0 {
		t.Fatalf("a used card is still shown: %+v", cards)
	}
	if err := svc.Redeem(ctxT(t), "c1"); !errors.Is(err, ErrCardNotUsable) {
		t.Fatalf("second use err = %v", err)
	}
	if keys := cx.keys(); len(keys) != 1 {
		t.Fatalf("consume sent %d times: %q", len(keys), keys)
	}
}

func TestUsedCardStaysHiddenAfterARefreshFailure(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))
	cx.consumeFn = func(string, string) (codex.Outcome, error) {
		cx.mu.Lock()
		cx.readErr = errOffline
		cx.mu.Unlock()
		return codex.OutcomeReset, nil
	}

	if err := svc.Redeem(ctxT(t), "c1"); err != nil {
		t.Fatal(err)
	}

	if cards := snapshotOf(t, svc, agent.Codex).Cards; len(cards) != 0 {
		t.Fatalf("cards = %+v", cards)
	}
}

func TestStaleRefreshDoesNotResurrectAUsedCard(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))

	reading := make(chan struct{})
	release := make(chan struct{})
	cx.mu.Lock()
	cx.readHook = func(codex.RateLimits) {
		close(reading)
		<-release
	}
	cx.mu.Unlock()
	stale := make(chan struct{})
	go func() { svc.Refresh(ctxT(t)); close(stale) }()
	<-reading
	cx.mu.Lock()
	cx.readHook = nil
	cx.mu.Unlock()

	if err := svc.Redeem(ctxT(t), "c1"); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-stale

	if cards := snapshotOf(t, svc, agent.Codex).Cards; len(cards) != 0 {
		t.Fatalf("a read from before the reset brought the card back: %+v", cards)
	}
}

func TestServerStatusesDisableCards(t *testing.T) {
	busy := credit("busy", time.Hour)
	busy.Status = codex.CreditRedeeming
	odd := credit("odd", 2*time.Hour)
	odd.Status = codex.CreditUnknown
	cx := &fakeCodex{limits: codexLimits(busy, odd)}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))

	cards := snapshotOf(t, svc, agent.Codex).Cards
	if cards[0].State != CardRedeeming || cards[1].State != CardUnavailable {
		t.Fatalf("cards = %+v", cards)
	}
	for _, id := range []string{"busy", "odd", "missing", ""} {
		if err := svc.Redeem(ctxT(t), id); !errors.Is(err, ErrCardNotUsable) {
			t.Errorf("Redeem(%q) err = %v", id, err)
		}
	}
	if len(cx.keys()) != 0 {
		t.Fatal("consumed a card the server marked")
	}
}

func TestOnlyOneUseAtATime(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour), credit("c2", 2*time.Hour))}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))
	started := make(chan struct{})
	release := make(chan struct{})
	cx.consumeFn = func(string, string) (codex.Outcome, error) {
		close(started)
		<-release
		return codex.OutcomeReset, nil
	}
	done := make(chan error, 1)
	go func() { done <- svc.Redeem(ctxT(t), "c1") }()
	<-started

	if err := svc.Redeem(ctxT(t), "c2"); !errors.Is(err, ErrRedeemInProgress) {
		t.Fatalf("parallel use of another card err = %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNoConsumeWhenTheKeyCannotBeRecorded(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc := newServiceWith(t, cx, failingLedger{Ledger: openTestLedger(t), beginErr: errors.New("disk full")})
	svc.Refresh(ctxT(t))

	if err := svc.Redeem(ctxT(t), "c1"); err == nil {
		t.Fatal("want an error")
	}
	if keys := cx.keys(); len(keys) != 0 {
		t.Fatalf("consumed without a recorded key: %q", keys)
	}
	if r := snapshotOf(t, svc, agent.Codex).Result; r == nil || !r.Failed {
		t.Fatalf("result = %+v", r)
	}
}

func TestWithoutALedgerNothingIsConsumed(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc := newServiceWith(t, cx, nil)
	svc.Refresh(ctxT(t))

	if err := svc.Redeem(ctxT(t), "c1"); !errors.Is(err, ErrNoLedger) {
		t.Fatalf("err = %v", err)
	}
	if len(cx.keys()) != 0 {
		t.Fatal("consumed without a ledger")
	}
	if cards := snapshotOf(t, svc, agent.Codex).Cards; len(cards) != 1 {
		t.Fatalf("cards = %+v", cards)
	}
}

func TestFinishFailureStillHidesTheUsedCard(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc := newServiceWith(t, cx, failingLedger{Ledger: openTestLedger(t), finishErr: errors.New("disk full")})
	svc.Refresh(ctxT(t))

	if err := svc.Redeem(ctxT(t), "c1"); err != nil {
		t.Fatal(err)
	}
	snap := snapshotOf(t, svc, agent.Codex)
	if len(snap.Cards) != 0 || snap.Result == nil || snap.Result.Failed {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestApplyCodexUpdateMergesSparseWindows(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits()}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t)) // weekly 55%, limit "codex"

	svc.ApplyCodexUpdate(codex.Snapshot{LimitID: "codex", Primary: &codex.Window{UsedPercent: 20, WindowDurationMins: 300}})
	wins := snapshotOf(t, svc, agent.Codex).Windows
	if len(wins) != 2 {
		t.Fatalf("windows = %+v", wins)
	}

	svc.ApplyCodexUpdate(codex.Snapshot{LimitID: "codex", Primary: &codex.Window{UsedPercent: 60, WindowDurationMins: 10080}})
	for _, w := range snapshotOf(t, svc, agent.Codex).Windows {
		if w.Kind == Weekly && w.UsedPercent != 60 {
			t.Fatalf("weekly not updated: %+v", w)
		}
		if w.Kind == FiveHour && w.UsedPercent != 20 {
			t.Fatalf("five-hour lost: %+v", w)
		}
	}

	svc.ApplyCodexUpdate(codex.Snapshot{LimitID: "other-model", Primary: &codex.Window{UsedPercent: 99, WindowDurationMins: 10080}})
	for _, w := range snapshotOf(t, svc, agent.Codex).Windows {
		if w.UsedPercent == 99 {
			t.Fatalf("another limit's update overwrote the plan's: %+v", w)
		}
	}
}
