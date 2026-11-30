package view

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/locales"
)

// TestTheArrowKeysScrollTheCompletionList keeps the highlighted command in
// sight as Up and Down move it past the list's visible end.
func TestTheArrowKeysScrollTheCompletionList(t *testing.T) {
	m := NewModel(newFakeCore())
	tt := newTester(t, m)
	typeInComposer(t, tt, "/")
	tt.Advance(time.Second)
	s, _ := m.Selected()
	ac, ok := m.activeCompletion(s, "/")
	if !ok || len(ac.items) < 8 {
		t.Fatalf("too few commands to scroll: %d", len(ac.items))
	}
	composer, _ := tt.Find(locales.ComposerPlaceholder())
	for i := 1; i < len(ac.items); i++ {
		tt.Key(0, ui.KeyDown)
		tt.Advance(time.Second)
		r, ok := tt.Find(ac.items[i].label)
		if !ok || r.Y+r.H > composer.Y {
			t.Fatalf("item %d (%s) is out of sight: %+v, composer at %v", i, ac.items[i].label, r, composer.Y)
		}
	}
	tt.Key(0, ui.KeyDown) // wraps to the first
	tt.Advance(time.Second)
	first, _ := tt.Find(ac.items[0].label)
	last, _ := tt.Find(ac.items[len(ac.items)-1].label)
	if first.Y >= last.Y || first.Y < 0 {
		t.Fatalf("the list did not come back to the top: first %+v, last %+v", first, last)
	}
}
