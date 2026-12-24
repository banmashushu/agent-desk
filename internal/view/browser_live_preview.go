package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

// ChromeLiveFrame updates the in-app floating live browser preview PiP card
// scoped to the session driving Chrome.
type ChromeLiveFrame struct {
	Active    bool
	Released  bool
	SessionID string
	Title     string
	Host      string
	Action    string
	ViaBridge bool
	PNG       []byte
}

type chromePreviewEntry struct {
	visible   bool
	active    bool
	sessionID string
	title     string
	host      string
	action    string
	viaBridge bool
	img       ui.ImageSource
	imgW      float32
	imgH      float32
}

type chromePreviewState struct {
	bySession map[string]*chromePreviewEntry
	expanded  bool
	hasPos    bool
	posX      float32
	posY      float32
}

func (p *chromePreviewState) entry(sessionID string) *chromePreviewEntry {
	if p.bySession == nil {
		p.bySession = map[string]*chromePreviewEntry{}
	}
	e, ok := p.bySession[sessionID]
	if !ok {
		e = &chromePreviewEntry{sessionID: sessionID}
		p.bySession[sessionID] = e
	}
	return e
}

func (m *Model) pruneChromePreview(live map[string]bool) {
	for id := range m.chromePreview.bySession {
		if id != "" && !live[id] {
			delete(m.chromePreview.bySession, id)
		}
	}
}

// UpdateChromePreview refreshes the floating live browser PiP card on the main thread.
func (m *Model) UpdateChromePreview(frame ChromeLiveFrame) {
	if frame.Active {
		e := m.chromePreview.entry(frame.SessionID)
		if len(frame.PNG) > 0 {
			if bmp, err := ui.DecodeBitmapScaled(frame.PNG, 720); err == nil && bmp != nil {
				bw, bh := bmp.Size()
				e.img = bmp
				e.imgW = float32(bw)
				e.imgH = float32(bh)
			}
		}
		e.visible = true
		e.active = true
		if frame.Title != "" {
			e.title = frame.Title
		}
		if frame.Host != "" {
			e.host = frame.Host
		}
		if frame.Action != "" {
			e.action = frame.Action
		}
		e.viaBridge = frame.ViaBridge
		return
	}
	if frame.Released {
		if frame.SessionID != "" {
			delete(m.chromePreview.bySession, frame.SessionID)
		} else {
			m.chromePreview.bySession = nil
		}
		return
	}
	// Keep the last frame visible while the turn is still running (idle pause
	// between Chrome actions), unless no frame was ever captured.
	markIdle := func(e *chromePreviewEntry) {
		e.active = false
		if e.img == nil {
			e.visible = false
		}
	}
	if frame.SessionID != "" {
		if e, ok := m.chromePreview.bySession[frame.SessionID]; ok {
			markIdle(e)
		}
		return
	}
	for _, e := range m.chromePreview.bySession {
		markIdle(e)
	}
}

// focusChromePreview asks the desktop to focus the tab of the session that
// owns the clicked preview (not whichever session acted last).
func (m *Model) focusChromePreview(sessionID string) {
	if m.settings.hooks == nil || m.settings.hooks.Automation.FocusChromeTab == nil {
		return
	}
	focus := m.settings.hooks.Automation.FocusChromeTab
	m.background(func() { _ = focus(sessionID) })
}

// visibleChromePreview returns the preview belonging to the currently visible
// conversation (primary or split pane), never leaking across unrelated sessions
// or full-page overlays like Settings / Overview / Workflow Canvas.
func (m *Model) visibleChromePreview() *chromePreviewEntry {
	if m.settingsOpen || m.overviewOpen || m.wfCanvas.open {
		return nil
	}
	if len(m.chromePreview.bySession) == 0 {
		return nil
	}
	canShow := func(e *chromePreviewEntry) bool {
		if e == nil || !e.visible {
			return false
		}
		if e.sessionID != "" {
			if snap, ok := m.session(e.sessionID); !ok || !snap.Status.Busy() {
				return false
			}
		}
		return true
	}
	if m.selected != "" {
		if e := m.chromePreview.bySession[m.selected]; canShow(e) {
			return e
		}
	}
	if m.splitID != "" && m.splitID != m.selected {
		if e := m.chromePreview.bySession[m.splitID]; canShow(e) {
			return e
		}
	}
	if e := m.chromePreview.bySession[""]; canShow(e) {
		return e
	}
	return nil
}

func (m *Model) chromeLivePreviewOverlay(c *ui.Context, tk *theme.Tokens) {
	e := m.visibleChromePreview()
	if e == nil {
		return
	}
	p := &m.chromePreview
	cardW := float32(380)
	if p.expanded {
		cardW = 620
	}
	imgH := float32(220)
	if e.imgW > 0 && e.imgH > 0 {
		imgH = cardW * (e.imgH / e.imgW)
		maxH := float32(280)
		if p.expanded {
			maxH = 420
		}
		if imgH > maxH {
			imgH = maxH
		}
		if imgH < 120 {
			imgH = 120
		}
	}
	cardH := float32(34)
	if e.img != nil {
		cardH += 1 + imgH
	}

	headerTitle := e.host
	if headerTitle == "" {
		headerTitle = e.title
	}
	if headerTitle == "" {
		headerTitle = locales.ChromePreviewTitle()
	}

	winW, winH := c.Size()
	const (
		minX = float32(8)
		minY = float32(40)
	)
	maxX := max(minX, winW-cardW-8)
	maxY := max(minY, winH-cardH-8)

	card := ui.Column(c).Absolute().Width(cardW).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgElevated).
		Border(1, tk.Border).
		Clip()

	curX, curY := float32(0), minY
	if winW > 0 && winH > 0 {
		if p.hasPos {
			curX = clampF32(p.posX, minX, maxX)
			curY = clampF32(p.posY, minY, maxY)
		} else {
			curX = clampF32(winW-cardW-24, minX, maxX)
			curY = clampF32(48, minY, maxY)
		}
		card.Left(curX).Top(curY)
	} else {
		card.Top(48).Right(24)
	}

	card.Children(func() {
		// Compact draggable header bar: left region moves the PiP card (double-click
		// snaps back to default top-right); right side keeps controls clickable.
		ui.Row(c).Height(34).Padding(0, 8, 0, 8).Gap(6).AlignItems(ui.Center).
			Background(tk.BgContainer).Children(func() {
			dragHandle := ui.Row(c).Grow(1).Basis(0).MinWidth(0).Height(34).Gap(6).
				AlignItems(ui.Center).Cursor(ui.CursorGrab)
			dragHandle.Children(func() {
				ui.Icon(c, lucide.GripVertical()).FontSize(12).TextColor(tk.TextDescription).Shrink(0)
				dotCol := tk.TextDescription
				if e.active {
					dotCol = tk.Success
				}
				ui.Box(c).Size(8, 8).Radius(4).Background(dotCol).Shrink(0)
				ui.Text(c, headerTitle).FontSize(11.5).FontWeight(600).TextColor(tk.Text).SingleLine().Shrink(1)
				if e.action != "" {
					ui.Text(c, "· "+e.action).FontSize(11).TextColor(tk.TextSecondary).SingleLine().Grow(1).MinWidth(0)
				} else {
					ui.Spacer(c)
				}
			})
			if dx, dy, ok := dragHandle.Dragged(); ok && winW > 0 && winH > 0 {
				if !p.hasPos {
					p.posX, p.posY = curX, curY
					p.hasPos = true
				}
				p.posX = clampF32(p.posX+dx, minX, maxX)
				p.posY = clampF32(p.posY+dy, minY, maxY)
			}
			if dragHandle.DoubleClicked() {
				p.hasPos = false
			}

			if m.settings.hooks != nil && m.settings.hooks.Automation.FocusChromeTab != nil {
				if action.ActionIcon(c, lucide.ExternalLink(), small(locales.ChromePreviewFocus())).Clicked() {
					m.focusChromePreview(e.sessionID)
				}
			}
			if e.active && m.settings.hooks != nil && m.settings.hooks.Automation.EmergencyStop != nil {
				stopBtn := ui.ButtonBase(c).Label(locales.ChromePreviewStop()).Row().
					Height(20).Padding(0, 7).AlignItems(ui.Center).Radius(10).
					Background(tk.Error).TextColor(tk.BgContainer).Cursor(ui.CursorPointer).Shrink(0)
				stopBtn.Children(func() {
					ui.Text(c, locales.ChromePreviewStop()).FontSize(10.5).FontWeight(600).SingleLine()
				})
				if stopBtn.Clicked() {
					m.settings.hooks.Automation.EmergencyStop()
					e.active = false
				}
			}
			sizeIcon := lucide.Maximize2()
			if p.expanded {
				sizeIcon = lucide.Minimize2()
			}
			if action.ActionIcon(c, sizeIcon, small(locales.ChromePreviewExpand())).Clicked() {
				p.expanded = !p.expanded
			}
			if action.ActionIcon(c, lucide.X(), small(locales.ChromePreviewClose())).Clicked() {
				e.visible = false
				e.img = nil
				e.imgW = 0
				e.imgH = 0
			}
		})
		// Live captured browser frame (shows page + glowing in-page virtual cursor).
		if e.img != nil {
			ui.Box(c).Height(1).Background(tk.BorderSecondary)
			ui.Box(c).Width(cardW).Height(imgH).Background(tk.BgLayout).Clip().Children(func() {
				ui.Image(c, e.img).Size(cardW, imgH)
			})
		}
	})
}
