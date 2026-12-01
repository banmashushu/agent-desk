package view

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/locales"
)

// TestTheComposerFitsANarrowWindow keeps every control of the single-pill
// composer comfortably sized, vertically centered, and inside the viewport.
func TestTheComposerFitsANarrowWindow(t *testing.T) {
	centerY := func(r ui.Rect) float64 { return float64(r.Y) + float64(r.H)/2 }
	for _, width := range []int{1280, 960, 820} {
		tt := ui.NewTester(NewModel(newFakeCore()).Root, width, 820)
		plus, ok0 := tt.Find(locales.ComposerMoreTools())
		text, ok1 := tt.Find(locales.ComposerPlaceholder())
		settings, okS := tt.Find(locales.ComposerSessionSettings())
		send, ok2 := tt.Find(locales.ComposerSend())
		if !ok0 || !ok1 || !okS || !ok2 {
			t.Fatalf("width %v: composer controls not found", width)
		}
		if text.X < plus.X+plus.W || text.W < 80 {
			t.Errorf("width %v: text box overlaps + or is too narrow: plus=%+v text=%+v", width, plus, text)
		}
		if send.X+send.W > float32(width) {
			t.Errorf("width %v: send button overflows window: send=%+v", width, send)
		}
		if math.Abs(centerY(plus)-centerY(text)) > 2.5 {
			t.Errorf("width %v: + and text not vertically centered: plus=%+v (cy=%.1f) text=%+v (cy=%.1f)", width, plus, centerY(plus), text, centerY(text))
		}
		if width >= 1280 {
			if send.X < text.X+text.W-2 {
				t.Errorf("width %v: expected single-row pill at desktop width: text=%+v send=%+v", width, text, send)
			}
			for name, r := range map[string]ui.Rect{"settings": settings, "send": send} {
				if math.Abs(centerY(plus)-centerY(r)) > 1.5 {
					t.Errorf("width %v: %s not vertically centered with +: plus=%+v (cy=%.1f) %s=%+v (cy=%.1f)", width, name, plus, centerY(plus), name, r, centerY(r))
				}
			}
		}
	}
}
