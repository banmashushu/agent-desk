package view

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/locales"
)

// TestTheComposerFitsANarrowWindow keeps every control of the composer
// inside it when the window leaves it little room.
func TestTheComposerFitsANarrowWindow(t *testing.T) {
	for _, width := range []int{1280, 960, 820} {
		tt := ui.NewTester(NewModel(newFakeCore()).Root, width, 820)
		text, ok := tt.Find(locales.ComposerPlaceholder())
		send, ok2 := tt.Find(locales.ComposerSend())
		if !ok || !ok2 {
			t.Fatalf("width %v: composer not found", width)
		}
		if right := text.X + text.W; send.X+send.W > right+8 {
			t.Errorf("width %v: send button ends at %v, past the composer's %v", width, send.X+send.W, right)
		}
	}
}
