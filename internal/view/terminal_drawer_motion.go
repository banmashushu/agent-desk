package view

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/motion"
)

// How the terminal drawer slides: up as it opens, back down as it closes.
var (
	drawerIn  = ui.Animation{Duration: 200 * time.Millisecond, Ease: motion.SoftEase}
	drawerOut = ui.Animation{Duration: 150 * time.Millisecond, Ease: motion.ExitEase}
)

type slideKey string

// slideUp shows build in a frame of height that slides up from the bottom
// as open turns on, and back down as it turns off. build runs only while
// some of it shows.
func slideUp(c *ui.Context, key string, open bool, height float32, build func()) {
	frame := ui.Box(c.Key(slideKey(key))).Shrink(0).Clip()
	target, anim := float32(0), drawerOut
	if open {
		target, anim = 1, drawerIn
	}
	shown := frame.AnimateTo("shown", target, anim)
	frame.Height(height * shown).Opacity(min(1, shown*2))
	if shown <= 0 {
		return
	}
	// Pinned to the frame's bottom, so the drawer rises with its edge
	// rather than unrolling from its top.
	frame.Children(func() {
		ui.Column(c).Absolute().Left(0).Right(0).Bottom(0).Height(height).Children(build)
	})
}
