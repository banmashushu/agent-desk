package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

// ChromeLiveFrame updates the in-app floating live browser preview PiP card.
type ChromeLiveFrame struct {
	Active    bool
	Title     string
	Host      string
	Action    string
	ViaBridge bool
	PNG       []byte
}

type chromePreviewState struct {
	visible   bool
	expanded  bool
	active    bool
	title     string
	host      string
	action    string
	viaBridge bool
	img       ui.ImageSource
	imgW      float32
	imgH      float32
}

// UpdateChromePreview refreshes the floating live browser PiP card on the main thread.
func (m *Model) UpdateChromePreview(frame ChromeLiveFrame) {
	if len(frame.PNG) > 0 {
		if bmp, err := ui.DecodeBitmapScaled(frame.PNG, 720); err == nil && bmp != nil {
			bw, bh := bmp.Size()
			m.chromePreview.img = bmp
			m.chromePreview.imgW = float32(bw)
			m.chromePreview.imgH = float32(bh)
		}
	}
	if frame.Active {
		m.chromePreview.visible = true
		m.chromePreview.active = true
		if frame.Title != "" {
			m.chromePreview.title = frame.Title
		}
		if frame.Host != "" {
			m.chromePreview.host = frame.Host
		}
		if frame.Action != "" {
			m.chromePreview.action = frame.Action
		}
		m.chromePreview.viaBridge = frame.ViaBridge
		return
	}
	// Keep the last frame visible so the user can inspect what the agent did,
	// unless no frame was ever captured.
	m.chromePreview.active = false
	if m.chromePreview.img == nil {
		m.chromePreview.visible = false
	}
}

func (m *Model) chromeLivePreviewOverlay(c *ui.Context, tk *theme.Tokens) {
	p := &m.chromePreview
	if !p.visible {
		return
	}
	cardW := float32(380)
	if p.expanded {
		cardW = 620
	}
	imgH := float32(220)
	if p.imgW > 0 && p.imgH > 0 {
		imgH = cardW * (p.imgH / p.imgW)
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

	headerTitle := p.host
	if headerTitle == "" {
		headerTitle = p.title
	}
	if headerTitle == "" {
		headerTitle = locales.ChromePreviewTitle()
	}

	ui.Column(c).
		Absolute().Top(48).Right(24).Width(cardW).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgElevated).
		Border(1, tk.Border).
		Clip().
		Children(func() {
			// Compact header bar with live status dot, current domain/action, Focus in Chrome, Stop & Close.
			ui.Row(c).Height(34).Padding(0, 8, 0, 10).Gap(6).AlignItems(ui.Center).
				Background(tk.BgContainer).Children(func() {
				dotCol := tk.TextDescription
				if p.active {
					dotCol = tk.Success
				}
				ui.Box(c).Size(8, 8).Radius(4).Background(dotCol).Shrink(0)
				ui.Text(c, headerTitle).FontSize(11.5).FontWeight(600).TextColor(tk.Text).SingleLine().Shrink(1)
				if p.action != "" {
					ui.Text(c, "· "+p.action).FontSize(11).TextColor(tk.TextSecondary).SingleLine().Grow(1).MinWidth(0)
				} else {
					ui.Spacer(c)
				}
				if m.settings.hooks != nil && m.settings.hooks.Automation.FocusChromeTab != nil {
					if action.ActionIcon(c, lucide.ExternalLink(), small(locales.ChromePreviewFocus())).Clicked() {
						go func() { _ = m.settings.hooks.Automation.FocusChromeTab() }()
					}
				}
				if p.active && m.settings.hooks != nil && m.settings.hooks.Automation.EmergencyStop != nil {
					stopBtn := ui.ButtonBase(c).Label(locales.ChromePreviewStop()).Row().
						Height(20).Padding(0, 7).AlignItems(ui.Center).Radius(10).
						Background(tk.Error).TextColor(tk.BgContainer).Cursor(ui.CursorPointer).Shrink(0)
					stopBtn.Children(func() {
						ui.Text(c, locales.ChromePreviewStop()).FontSize(10.5).FontWeight(600).SingleLine()
					})
					if stopBtn.Clicked() {
						m.settings.hooks.Automation.EmergencyStop()
						p.active = false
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
					p.visible = false
				}
			})
			// Live captured browser frame (shows page + glowing in-page virtual cursor).
			if p.img != nil {
				ui.Box(c).Height(1).Background(tk.BorderSecondary)
				ui.Box(c).Width(cardW).Height(imgH).Background(tk.BgLayout).Clip().Children(func() {
					ui.Image(c, p.img).Size(cardW, imgH)
				})
			}
		})
}
