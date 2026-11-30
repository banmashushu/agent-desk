package view

import (
	"testing"
	"time"

	"agent-desk/locales"
)

// TestTheTerminalDrawerSlidesAway keeps the drawer on screen while it
// slides down after it is closed, and gone after.
func TestTheTerminalDrawerSlidesAway(t *testing.T) {
	m := NewModel(newFakeCore())
	tt := newTester(t, m)
	// The header's button is named so too.
	base := countText(tt, locales.TerminalTitle())
	m.ToggleTerminal()
	tt.Frame()
	tt.Advance(time.Second)
	if countText(tt, locales.TerminalTitle()) != base+1 {
		t.Fatalf("the drawer did not open: %q", tt.Texts())
	}
	if err := tt.Click(locales.TerminalClose()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(30 * time.Millisecond)
	if m.termOpen || countText(tt, locales.TerminalTitle()) != base+1 {
		t.Fatalf("open %v; the drawer left without its animation", m.termOpen)
	}
	tt.Advance(time.Second)
	if countText(tt, locales.TerminalTitle()) != base {
		t.Fatal("the drawer stayed after closing")
	}
}
