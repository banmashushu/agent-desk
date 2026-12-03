package agent

import (
	"testing"
	"time"
)

func TestWithItemLeavesOriginalUntouched(t *testing.T) {
	base := Snapshot{ID: "s1", Items: []Item{{ID: "a", Kind: ItemUser, Text: "hi"}}}
	next := base.WithItem(Item{ID: "b", Kind: ItemAgent, Text: "hello"})

	if len(base.Items) != 1 {
		t.Fatalf("original changed: %d items", len(base.Items))
	}
	if len(next.Items) != 2 || next.Items[1].ID != "b" {
		t.Fatalf("next items = %+v", next.Items)
	}
}

func TestWithItemDoesNotShareSpareCapacity(t *testing.T) {
	items := make([]Item, 1, 8)
	items[0] = Item{ID: "a"}
	base := Snapshot{Items: items}

	left := base.WithItem(Item{ID: "left"})
	right := base.WithItem(Item{ID: "right"})

	if left.Items[1].ID != "left" || right.Items[1].ID != "right" {
		t.Fatalf("snapshots share a backing array: left=%q right=%q", left.Items[1].ID, right.Items[1].ID)
	}
}

func TestWithStatusAndLive(t *testing.T) {
	at := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	base := Snapshot{Status: StatusIdle}

	next := base.WithStatus(StatusWorking, at).WithLive(Item{ID: "m1", Kind: ItemAgent, Text: "partial"})

	if base.Status != StatusIdle || base.Live != nil {
		t.Fatalf("original changed: %+v", base)
	}
	if next.Status != StatusWorking || !next.UpdatedAt.Equal(at) {
		t.Fatalf("next = %+v", next)
	}
	if next.Live == nil || next.Live.ID != "m1" || next.Live.Text != "partial" {
		t.Fatalf("live = %+v", next.Live)
	}
}

func TestWithLiveCopiesTheItem(t *testing.T) {
	it := Item{ID: "m1", Text: "one"}
	s := Snapshot{}.WithLive(it)
	it.Text = "changed"
	if s.Live.Text != "one" {
		t.Fatalf("live shares the caller's item: %q", s.Live.Text)
	}
}

func TestCompleteLiveMovesItIntoItems(t *testing.T) {
	base := Snapshot{Items: []Item{{ID: "u1", Kind: ItemUser}}}.
		WithLive(Item{ID: "m1", Kind: ItemAgent, Text: "partial"})

	done := base.CompleteLive("final text")

	if done.Live != nil {
		t.Fatalf("live still set: %+v", done.Live)
	}
	last, _ := done.LastItem()
	if last.ID != "m1" || last.Text != "final text" {
		t.Fatalf("last = %+v", last)
	}
	if base.Live == nil || len(base.Items) != 1 {
		t.Fatalf("original changed: %+v", base)
	}
}

func TestCompleteLiveWithoutLiveIsNoop(t *testing.T) {
	s := Snapshot{Items: []Item{{ID: "u1"}}}
	if got := s.CompleteLive("x"); len(got.Items) != 1 || got.Live != nil {
		t.Fatalf("got = %+v", got)
	}
}

func TestLastItem(t *testing.T) {
	if _, ok := (Snapshot{}).LastItem(); ok {
		t.Fatal("empty snapshot reported a last item")
	}
	s := Snapshot{Items: []Item{{ID: "a"}, {ID: "b"}}}
	last, ok := s.LastItem()
	if !ok || last.ID != "b" {
		t.Fatalf("last = %+v, ok = %v", last, ok)
	}
}

func TestStatusBusy(t *testing.T) {
	busy := map[Status]bool{
		StatusIdle:        false,
		StatusWorking:     true,
		StatusWaiting:     true,
		StatusDone:        false,
		StatusFailed:      false,
		StatusInterrupted: false,
	}
	for s, want := range busy {
		if got := s.Busy(); got != want {
			t.Errorf("%v.Busy() = %v, want %v", s, got, want)
		}
	}
}

func TestProviderValid(t *testing.T) {
	for _, p := range []Provider{Claude, Codex, Antigravity, "zcode", "gemini", "opencode", "my-agent_2"} {
		if !p.Valid() {
			t.Errorf("%q should be valid", p)
		}
	}
	for _, bad := range []Provider{"", "-bad", "9num", "HasUpper", "has space", "../escape", "a/b"} {
		if bad.Valid() {
			t.Errorf("%q should be invalid", bad)
		}
	}
}
