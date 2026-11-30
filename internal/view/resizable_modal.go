package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// modalBoxSize keeps a user-customized modal width/height (0 means auto-fit
// the current window) so both Git Tree and Diff modals can be dragged to any
// preferred size or double-clicked to reset back to auto-fit.
type modalBoxSize struct {
	customW float32
	customH float32
}

// resolve returns the effective width and height for the current window frame,
// honoring any user-dragged custom size while staying clamped to the viewport.
func (s *modalBoxSize) resolve(c *ui.Context, fallbackW, fallbackH float32) (w, h float32) {
	maxW, maxH := responsiveModalSize(c, fallbackW, fallbackH)
	if s.customW > 0 {
		w = clampF32(s.customW, 640, maxW)
	} else {
		w = maxW
	}
	if s.customH > 0 {
		h = clampF32(s.customH, 360, maxH)
	} else {
		h = maxH
	}
	return w, h
}

// resizeChrome wraps modal body content with draggable right-edge, bottom-edge,
// and bottom-right corner resize handles so the user can freely customize the
// modal's width and height. Double-clicking any handle resets to auto-fit.
func (s *modalBoxSize) resizeChrome(c *ui.Context, tk *theme.Tokens, curW, curH float32, body func()) {
	winW, winH := c.Size()
	maxW := curW
	if winW > 0 {
		maxW = max(float32(640), winW-32)
	}
	maxH := curH
	if winH > 0 {
		maxH = max(float32(360), winH-110)
	}

	applyDelta := func(dx, dy float32) {
		if dx != 0 {
			base := s.customW
			if base <= 0 {
				base = curW
			}
			// Centered modal grows equally on both sides, so 2*dx keeps the
			// right edge tracking the pointer.
			s.customW = clampF32(base+dx*2, 640, maxW)
		}
		if dy != 0 {
			base := s.customH
			if base <= 0 {
				base = curH
			}
			s.customH = clampF32(base+dy*2, 360, maxH)
		}
	}

	ui.Column(c).Height(curH).Gap(0).Children(func() {
		ui.Row(c).Grow(1).Basis(0).MinHeight(0).Gap(0).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Children(body)
			// Right-edge horizontal resize handle.
			rightHandle := ui.Box(c).Width(8).Shrink(0).Cursor(ui.CursorResizeEW).Margin(0, -8, 0, 4)
			if dx, _, ok := rightHandle.Dragged(); ok {
				applyDelta(dx, 0)
			}
			if rightHandle.DoubleClicked() {
				s.customW = 0
			}
		})
		// Bottom edge + bottom-right corner resize grip.
		ui.Row(c).Height(10).Shrink(0).AlignItems(ui.Center).Margin(2, -8, -10, 0).Children(func() {
			bottomHandle := ui.Box(c).Grow(1).Height(10).Cursor(ui.CursorResizeNS)
			if _, dy, ok := bottomHandle.Dragged(); ok {
				applyDelta(0, dy)
			}
			if bottomHandle.DoubleClicked() {
				s.customH = 0
			}
			corner := ui.Box(c).Size(14, 14).Shrink(0).Cursor(ui.CursorResizeNWSE).
				Radius(3).AlignItems(ui.End).Justify(ui.End)
			if corner.Hovered() || corner.Pressed() {
				corner.Background(tk.FillTertiary)
			}
			corner.Children(func() {
				// Subtle diagonal grip indicator dots.
				ui.Box(c).Size(6, 6).Radius(2).Background(tk.Border)
			})
			if dx, dy, ok := corner.Dragged(); ok {
				applyDelta(dx, dy)
			}
			if corner.DoubleClicked() {
				s.customW = 0
				s.customH = 0
			}
		})
	})
}
