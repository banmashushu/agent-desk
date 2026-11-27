package quota

import (
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/codex"
	"agent-desk/internal/store"
)

func TestRedeemRecordsTheKeyBeforeCalling(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc, ledger := newService(t, cx, nil)
	svc.Refresh(ctxT(t))
	cx.consumeFn = func(creditID, key string) (codex.Outcome, error) {
		r, ok := ledger.Get(creditID)
		if !ok || r.State != store.StatePending || r.Key != key {
			t.Errorf("ledger before the call = %+v, %v", r, ok)
		}
		cx.setLimits(codexLimits())
		return codex.OutcomeReset, nil
	}

	if err := svc.Redeem(ctxT(t), "c1"); err != nil {
		t.Fatal(err)
	}

	if r, _ := ledger.Get("c1"); r.State != store.StateDone || r.Outcome != string(codex.OutcomeReset) {
		t.Fatalf("ledger after = %+v", r)
	}
	snap := snapshotOf(t, svc, agent.Codex)
	if snap.Result == nil || snap.Result.CreditID != "c1" || snap.Result.Outcome != codex.OutcomeReset || snap.Result.Failed {
		t.Fatalf("result = %+v", snap.Result)
	}
	if len(snap.Cards) != 0 {
		t.Fatalf("cards not refreshed after the reset: %+v", snap.Cards)
	}
	if cx.reads != 2 {
		t.Fatalf("rate limits read %d times, want a refresh after the reset", cx.reads)
	}
}

func TestRedeemFailureLeavesTheOutcomeUnknownAndRetriesWithTheSameKey(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc, ledger := newService(t, cx, nil)
	svc.Refresh(ctxT(t))
	cx.consumeFn = func(string, string) (codex.Outcome, error) { return "", errOffline }

	if err := svc.Redeem(ctxT(t), "c1"); !errors.Is(err, errOffline) {
		t.Fatalf("err = %v", err)
	}
	snap := snapshotOf(t, svc, agent.Codex)
	if snap.Cards[0].State != CardUnknown || snap.Result == nil || !snap.Result.Failed {
		t.Fatalf("snapshot = %+v", snap)
	}
	if r, _ := ledger.Get("c1"); r.State != store.StatePending {
		t.Fatalf("ledger = %+v, want still pending", r)
	}

	cx.consumeFn = func(string, string) (codex.Outcome, error) { return codex.OutcomeAlreadyRedeemed, nil }
	if err := svc.Redeem(ctxT(t), "c1"); err != nil {
		t.Fatal(err)
	}
	keys := cx.keys()
	if len(keys) != 2 || keys[0] != keys[1] {
		t.Fatalf("keys = %q, want the same key for the retry", keys)
	}
	if seq := snapshotOf(t, svc, agent.Codex).Result.Seq; seq != 2 {
		t.Fatalf("result seq = %d, want 2", seq)
	}
}

func TestRedeemRefusesASecondUseWhileOneRuns(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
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

	if snap := snapshotOf(t, svc, agent.Codex); snap.Cards[0].State != CardRedeeming {
		t.Fatalf("card state = %v, want redeeming", snap.Cards[0].State)
	}
	if err := svc.Redeem(ctxT(t), "c1"); !errors.Is(err, ErrRedeemInProgress) {
		t.Fatalf("second redeem err = %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRedeemWithoutCodex(t *testing.T) {
	svc, _ := newService(t, nil, nil)
	if err := svc.Redeem(ctxT(t), "c1"); !errors.Is(err, ErrNoCodex) {
		t.Fatalf("err = %v", err)
	}
}

func TestRedeemNothingToResetKeepsTheCard(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour))}
	svc, _ := newService(t, cx, nil)
	svc.Refresh(ctxT(t))
	cx.consumeFn = func(string, string) (codex.Outcome, error) { return codex.OutcomeNothingToReset, nil }

	if err := svc.Redeem(ctxT(t), "c1"); err != nil {
		t.Fatal(err)
	}
	snap := snapshotOf(t, svc, agent.Codex)
	if snap.Result.Outcome != codex.OutcomeNothingToReset || len(snap.Cards) != 1 || snap.Cards[0].State != CardAvailable {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestPendingFromAnEarlierRunShowsAsUnknown(t *testing.T) {
	cx := &fakeCodex{limits: codexLimits(credit("c1", time.Hour), credit("c2", 2*time.Hour))}
	svc, ledger := newService(t, cx, nil)
	if _, err := ledger.Begin("c1", func() string { return "old-key" }); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Begin("gone", func() string { return "gone-key" }); err != nil {
		t.Fatal(err)
	}

	svc.Refresh(ctxT(t))

	cards := snapshotOf(t, svc, agent.Codex).Cards
	if cards[0].ID != "c1" || cards[0].State != CardUnknown || cards[1].State != CardAvailable {
		t.Fatalf("cards = %+v", cards)
	}
	if r, _ := ledger.Get("gone"); r.State != store.StateDone {
		t.Fatalf("a pending credit the server no longer lists stayed pending: %+v", r)
	}
	if r, _ := ledger.Get("c1"); r.State != store.StatePending {
		t.Fatalf("c1 = %+v, want still pending until the user retries", r)
	}
	if len(cx.keys()) != 0 {
		t.Fatal("retried automatically")
	}
}
