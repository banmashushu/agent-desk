package agent

import (
	"testing"
	"time"
)

func TestWithApprovalAndWithoutApproval(t *testing.T) {
	a := Approval{ID: "a1", Kind: ApprovalCommand, Title: "rm -rf build", Options: []Decision{Allow, Deny}}
	base := Snapshot{}

	waiting := base.WithApproval(a)
	if len(base.Approvals) != 0 {
		t.Fatal("original changed")
	}
	if len(waiting.Approvals) != 1 || waiting.Approvals[0].ID != "a1" {
		t.Fatalf("approvals = %+v", waiting.Approvals)
	}

	again := waiting.WithApproval(Approval{ID: "a1", Title: "changed"})
	if len(again.Approvals) != 1 || again.Approvals[0].Title != "changed" {
		t.Fatalf("a repeated ID should replace: %+v", again.Approvals)
	}

	cleared := again.WithoutApproval("a1")
	if len(cleared.Approvals) != 0 || len(again.Approvals) != 1 {
		t.Fatalf("cleared = %+v, again = %+v", cleared.Approvals, again.Approvals)
	}
	if got := cleared.WithoutApproval("missing"); len(got.Approvals) != 0 {
		t.Fatal("removing a missing approval changed something")
	}
}

func TestApprovalOffers(t *testing.T) {
	a := Approval{Options: []Decision{Allow, DenyAndStop}}
	if !a.Offers(Allow) || !a.Offers(DenyAndStop) || a.Offers(Deny) {
		t.Fatalf("offers wrong for %+v", a.Options)
	}
}

func TestWithLiveDeltaAppends(t *testing.T) {
	s := Snapshot{}.WithLive(Item{ID: "m1", Kind: ItemAgent, Text: "Hel"})
	next := s.WithLiveDelta("m1", "lo")
	if next.Live.Text != "Hello" || s.Live.Text != "Hel" {
		t.Fatalf("next = %q, original = %q", next.Live.Text, s.Live.Text)
	}
	if other := next.WithLiveDelta("other", "x"); other.Live.Text != "Hello" {
		t.Fatal("a delta for another item changed the live one")
	}
	if none := (Snapshot{}).WithLiveDelta("m1", "x"); none.Live != nil {
		t.Fatal("a delta without a live item made one")
	}
}

func TestCompleteItemReplacesLiveWithTheFinalItem(t *testing.T) {
	s := Snapshot{}.WithLive(Item{ID: "m1", Kind: ItemAgent, Text: "partial"})
	done := s.CompleteItem(Item{ID: "m1", Kind: ItemAgent, Text: "final"})
	if done.Live != nil || len(done.Items) != 1 || done.Items[0].Text != "final" {
		t.Fatalf("done = %+v", done)
	}
	other := s.CompleteItem(Item{ID: "t1", Kind: ItemTool, Title: "ls"})
	if other.Live == nil || len(other.Items) != 1 {
		t.Fatalf("completing another item dropped the live one: %+v", other)
	}
}

func TestDecisionValid(t *testing.T) {
	for _, d := range []Decision{Allow, AllowForSession, Deny, DenyAndStop} {
		if !d.Valid() {
			t.Errorf("%q invalid", d)
		}
	}
	if Decision("maybe").Valid() {
		t.Error("unknown decision valid")
	}
}

func TestEventsAreEvents(t *testing.T) {
	events := []Event{
		SessionStarted{ProviderID: "t1", Model: "m"}, TurnStarted{TurnID: "u1"},
		TurnEnded{Status: StatusDone}, ItemStarted{Item: Item{ID: "i"}}, ItemDelta{ID: "i", Delta: "x"},
		ItemCompleted{Item: Item{ID: "i"}}, ApprovalRequested{Approval: Approval{ID: "a"}},
		ApprovalResolved{ID: "a"}, Notice{Message: "m"}, Disconnected{},
	}
	for _, e := range events {
		e.isEvent()
	}
	_ = time.Second
}
