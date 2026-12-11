package desktop

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"agent-desk/internal/view"
	"agent-desk/locales"
)

// trayController manages the native macOS menu bar status item and its
// floating flyout showing waiting approvals, active sessions, and live quotas.
type trayController struct {
	shell *shell
	tray  *mygo.Tray

	mu           sync.Mutex
	flyout       *mygo.Window
	unsub        func()
	lastClosedAt time.Time
	lastTitle    string
	titleSet     bool
	throttleTmr  *time.Timer
	destroyed    bool

	// onMain runs a function on the main thread without waiting for it;
	// pending is set while a look at the desk waits there.
	onMain             func(func())
	now                func() time.Time
	minRefreshInterval time.Duration
	reopenGuard        time.Duration
	pending            atomic.Bool
}

func newTrayController(s *shell) *trayController {
	return &trayController{
		shell:              s,
		onMain:             func(f func()) { go mygo.RunOnMain(f) },
		now:                time.Now,
		minRefreshInterval: 150 * time.Millisecond,
		reopenGuard:        180 * time.Millisecond,
	}
}

func (tc *trayController) nowTime() time.Time {
	if tc.now != nil {
		return tc.now()
	}
	return time.Now()
}

func (tc *trayController) start() {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		Icon:           trayIconPNG(),
		IconIsTemplate: true,
		ToolTip:        locales.AppName(),
	})
	if err != nil {
		slog.Warn("menu bar tray unavailable", "error", err)
		return
	}
	tc.tray = tray
	if runtime.GOOS == "linux" {
		tray.SetMenu(tc.contextMenu())
	} else {
		tray.OnClick(tc.toggleFlyout)
		tray.OnRightClick(tc.popupMenu)
	}
	tc.syncTitle()
	tc.unsub = tc.shell.eng.desk.Subscribe(tc.onDeskChange)
}

func (tc *trayController) destroy() {
	if tc.unsub != nil {
		tc.unsub()
		tc.unsub = nil
	}
	tc.mu.Lock()
	tc.destroyed = true
	if tc.throttleTmr != nil {
		tc.throttleTmr.Stop()
		tc.throttleTmr = nil
	}
	fly := tc.flyout
	tc.flyout = nil
	tc.mu.Unlock()
	if fly != nil {
		fly.Close()
	}
	if tc.tray != nil {
		tc.tray.Destroy()
		tc.tray = nil
	}
}

// onDeskChange runs on the engine's goroutines, but the tray and the model
// belong to the main thread, where the tray also goes away as agent-desk
// quits: it coalesces rapid streaming bursts so the menu bar status item and
// open flyout never flood the main thread.
func (tc *trayController) onDeskChange() {
	if tc.pending.Swap(true) {
		return
	}
	if tc.minRefreshInterval <= 0 {
		tc.onMain(tc.flushDeskChange)
		return
	}
	tc.mu.Lock()
	if tc.destroyed {
		tc.mu.Unlock()
		tc.pending.Store(false)
		return
	}
	tc.throttleTmr = time.AfterFunc(tc.minRefreshInterval, func() {
		tc.mu.Lock()
		destroyed := tc.destroyed
		tc.throttleTmr = nil
		tc.mu.Unlock()
		if destroyed {
			tc.pending.Store(false)
			return
		}
		tc.onMain(tc.flushDeskChange)
	})
	tc.mu.Unlock()
}

func (tc *trayController) flushDeskChange() {
	tc.pending.Store(false)
	tc.mu.Lock()
	destroyed := tc.destroyed
	fly := tc.flyout
	tc.mu.Unlock()
	if destroyed {
		return
	}
	tc.syncTitle()
	if fly != nil {
		if tc.shell != nil && tc.shell.model != nil {
			tc.shell.model.Refresh()
		}
		fly.Invalidate()
	}
}

func (tc *trayController) syncTitle() {
	if tc.tray == nil || tc.shell == nil || tc.shell.model == nil {
		return
	}
	working, waiting := tc.shell.model.TraySummary()
	title := formatTrayTitle(working, waiting)
	tc.mu.Lock()
	unchanged := tc.titleSet && tc.lastTitle == title
	if !unchanged {
		tc.titleSet = true
		tc.lastTitle = title
	}
	tc.mu.Unlock()
	if unchanged {
		return
	}
	tc.tray.SetTitle(title)
}

func formatTrayTitle(working, waiting int) string {
	switch {
	case waiting > 0:
		return fmt.Sprintf("⚠ %d", waiting)
	case working > 0:
		return fmt.Sprintf("● %d", working)
	default:
		return ""
	}
}

// shouldSkipToggleBounce reports whether a tray click arrived immediately after
// the flyout closed (e.g., outside-click dismiss on mouseDown followed by
// status-item OnClick on mouseUp) and should not bounce the flyout back open.
func (tc *trayController) shouldSkipToggleBounce(now time.Time) bool {
	if tc.reopenGuard <= 0 || tc.lastClosedAt.IsZero() {
		return false
	}
	d := now.Sub(tc.lastClosedAt)
	return d >= 0 && d < tc.reopenGuard
}

// deferFlyoutAction closes the flyout and runs fn on the next main-loop turn,
// never synchronously inside TrayFlyoutView's SurfaceFrame render pass (where
// destroying the active Metal surface/window mid-frame can wedge the UI).
func (tc *trayController) deferFlyoutAction(fn func()) {
	tc.onMain(func() {
		tc.closeFlyout()
		if fn != nil {
			fn()
		}
	})
}

func (tc *trayController) toggleFlyout() {
	if tc.tray == nil {
		return
	}
	now := tc.nowTime()
	tc.mu.Lock()
	if tc.destroyed {
		tc.mu.Unlock()
		return
	}
	existing := tc.flyout
	if existing != nil {
		tc.flyout = nil
		tc.lastClosedAt = now
		tc.mu.Unlock()
		existing.Close()
		return
	}
	if tc.shouldSkipToggleBounce(now) {
		tc.mu.Unlock()
		return
	}
	tc.mu.Unlock()

	tc.shell.model.Refresh()
	hooks := view.TrayFlyoutHooks{
		OpenWindow: func() {
			tc.deferFlyoutAction(func() { tc.shell.do(func() {}) })
		},
		OpenSession: func(id string) {
			tc.deferFlyoutAction(func() { tc.shell.do(func() { tc.shell.model.OpenSession(id) }) })
		},
		NewSession: func() {
			tc.deferFlyoutAction(func() { tc.shell.do(func() { tc.shell.model.NewSession() }) })
		},
		Quit: func() {
			tc.deferFlyoutAction(func() { mygo.App.Quit() })
		},
	}
	// Use a non-activating translucent flyout panel instead of macOS NSPopover
	// (Popover: true): NSPopover forces activateIgnoringOtherApps (causing Space
	// switching flicker from fullscreen/other Spaces) and hits macOS 26
	// transient close/re-anchor races when status-item updates arrive.
	fly := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:         tc.tray,
		Placement:    mygo.PlacementBottom,
		Gap:          6,
		Width:        348,
		Height:       460,
		Focusable:    true,
		Shadow:       true,
		Vibrancy:     mygo.VibrancyPopover,
		CornerRadius: 12,
		Content: ui.View(func(c *ui.Context) {
			tc.shell.model.TrayFlyoutView(c, hooks)
		}),
	})
	tc.mu.Lock()
	tc.flyout = fly
	tc.mu.Unlock()
	fly.OnClosed(func() {
		tc.mu.Lock()
		if tc.flyout == fly {
			tc.flyout = nil
			tc.lastClosedAt = tc.nowTime()
		}
		tc.mu.Unlock()
	})
}

func (tc *trayController) closeFlyout() {
	tc.mu.Lock()
	fly := tc.flyout
	if fly != nil {
		tc.flyout = nil
		tc.lastClosedAt = tc.nowTime()
	}
	tc.mu.Unlock()
	if fly != nil {
		fly.Close()
	}
}

func (tc *trayController) contextMenu() *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{
			Label: locales.TrayOpenWindow(),
			Click: func(*mygo.MenuItem, *mygo.Window) { tc.shell.do(func() {}) },
		},
		{
			Label: locales.TrayNewSession(),
			Click: func(*mygo.MenuItem, *mygo.Window) { tc.shell.do(func() { tc.shell.model.NewSession() }) },
		},
		mygo.Separator(),
		{
			Label: locales.TrayQuit(),
			Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() },
		},
	})
}

func (tc *trayController) popupMenu() {
	if tc.tray == nil {
		return
	}
	tc.closeFlyout()
	tc.tray.SetMenu(tc.contextMenu())
	defer tc.tray.SetMenu(nil)
	tc.tray.PopUpMenu()
}

// trayIconPNG draws a crisp 36x36 (18pt @2x Retina) monochrome template PNG
// depicting a rounded terminal/agent glyph (>_) in solid black on transparent
// so macOS automatically tints it for light and dark menu bars.
func trayIconPNG() []byte {
	const size = 36
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	ink := color.NRGBA{A: 255}

	plot := func(x, y int) {
		if x >= 0 && x < size && y >= 0 && y < size {
			img.SetNRGBA(x, y, ink)
		}
	}
	fillRect := func(x0, y0, x1, y1 int) {
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				plot(x, y)
			}
		}
	}

	// Outer rounded-rectangle frame (thickness 3px, inset 3px).
	const m, t = 3, 2
	// Top & bottom edges (leave 3px corner cutouts).
	fillRect(m+3, m, size-1-m-3, m+t)
	fillRect(m+3, size-1-m-t, size-1-m-3, size-1-m)
	// Left & right edges.
	fillRect(m, m+3, m+t, size-1-m-3)
	fillRect(size-1-m-t, m+3, size-1-m, size-1-m-3)
	// Rounded corner pixels.
	corners := [][2]int{
		{m + 1, m + 2}, {m + 2, m + 1}, {m + 2, m + 2},
		{size - 1 - m - 1, m + 2}, {size - 1 - m - 2, m + 1}, {size - 1 - m - 2, m + 2},
		{m + 1, size - 1 - m - 2}, {m + 2, size - 1 - m - 1}, {m + 2, size - 1 - m - 2},
		{size - 1 - m - 1, size - 1 - m - 2}, {size - 1 - m - 2, size - 1 - m - 1}, {size - 1 - m - 2, size - 1 - m - 2},
	}
	for _, pt := range corners {
		plot(pt[0], pt[1])
	}

	// Prompt chevron ">" on the left half.
	for i := 0; i <= 5; i++ {
		fillRect(10+i, 12+i, 12+i, 13+i)
		fillRect(10+i, 23-i, 12+i, 24-i)
	}
	// Cursor underscore "_" on the right half.
	fillRect(19, 22, 26, 24)

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
