package view

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/locales"
)

// TestTheComposerFitsANarrowWindow keeps every control of the single-pill
// composer comfortably sized and inside the viewport even when narrow.
func TestTheComposerFitsANarrowWindow(t *testing.T) {
	for _, width := range []int{1280, 960, 820} {
		tt := ui.NewTester(NewModel(newFakeCore()).Root, width, 820)
		plus, ok0 := tt.Find(locales.ComposerMoreTools())
		text, ok1 := tt.Find(locales.ComposerPlaceholder())
		send, ok2 := tt.Find(locales.ComposerSend())
		if !ok0 || !ok1 || !ok2 {
			t.Fatalf("width %v: composer controls not found", width)
		}
		if text.X < plus.X+plus.W || text.W < 80 {
			t.Errorf("width %v: text box overlaps + or is too narrow: plus=%+v text=%+v", width, plus, text)
		}
		if send.X+send.W > float32(width) {
			t.Errorf("width %v: send button overflows window: send=%+v", width, send)
		}
		if width >= 1280 && send.X < text.X+text.W-2 {
			t.Errorf("width %v: expected single-row pill at desktop width: text=%+v send=%+v", width, text, send)
		}
	}
}
