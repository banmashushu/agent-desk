package view

import (
	"fmt"
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

var visualZoomSteps = []float32{0.25, 0.5, 0.75, 1.0, 1.25, 1.5, 2.0, 3.0, 4.0}

func (st *codePreviewState) ensureSVGParsed() (*ui.SVG, string) {
	src := st.currentText()
	if st.svgCacheDone && st.svgCacheSrc == src {
		return st.svgCache, st.svgCacheErr
	}
	st.svgCacheSrc = src
	st.svgCacheDone = true
	svg, err := ui.ParseSVG([]byte(src))
	if err != nil {
		st.svgCache = nil
		st.svgCacheErr = err.Error()
		return nil, st.svgCacheErr
	}
	st.svgCache = svg
	st.svgCacheErr = ""
	return svg, ""
}

func stepVisualZoom(cur, fitScale float32, dir int) float32 {
	base := cur
	if base <= 0 {
		base = fitScale
		if base <= 0 {
			base = 1
		}
	}
	if dir > 0 {
		for _, s := range visualZoomSteps {
			if s > base+0.01 {
				return s
			}
		}
		return visualZoomSteps[len(visualZoomSteps)-1]
	}
	for i := len(visualZoomSteps) - 1; i >= 0; i-- {
		if visualZoomSteps[i] < base-0.01 {
			return visualZoomSteps[i]
		}
	}
	return visualZoomSteps[0]
}

func formatByteSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	default:
		return fmt.Sprintf("%.2f MB", float64(n)/(1024.0*1024.0))
	}
}

func fitVisualSize(natW, natH, maxW, maxH float32, isVector bool) (w, h, scale float32) {
	if natW <= 0 || natH <= 0 {
		side := min(maxW, maxH, 240)
		side = max(side, 64)
		return side, side, 1
	}
	scale = min(maxW/natW, maxH/natH)
	if isVector {
		// Vector SVGs (such as 24x24 icons) stay crisp when enlarged for inspection;
		// cap auto-fit enlargement so tiny icons display cleanly around ~240px.
		maxSide := max(natW, natH)
		if maxSide < 240 {
			target := min(float32(240), maxW, maxH)
			scale = min(scale, target/maxSide)
		} else if scale > 1 {
			scale = 1
		}
	} else if scale > 1 {
		scale = 1
	}
	if scale <= 0 {
		scale = 1
	}
	return max(16, natW*scale), max(16, natH*scale), scale
}

func (m *Model) codePreviewVisualPane(c *ui.Context, tk *theme.Tokens, paneW, paneH float32) {
	st := &m.codePreview
	var src ui.ImageSource
	var natW, natH float32
	var format string
	var sizeBytes int64
	var parseErr string
	isVector := st.kind == previewKindSVG

	if isVector {
		svg, errStr := st.ensureSVGParsed()
		format = "SVG"
		sizeBytes = int64(len(st.currentText()))
		if errStr != "" || svg == nil {
			parseErr = errStr
		} else {
			src = svg
			natW, natH = svg.Size()
		}
	} else {
		src = st.imgSrc
		natW, natH = st.imgW, st.imgH
		format = st.imgFormat
		sizeBytes = st.fileSize
	}

	availW := max(paneW-56, 200)
	availH := max(paneH-130, 180)
	fitW, fitH, fitScale := fitVisualSize(natW, natH, availW, availH, isVector)

	dispW, dispH := fitW, fitH
	if st.visualZoom > 0 {
		baseW, baseH := natW, natH
		if baseW <= 0 || baseH <= 0 {
			baseW, baseH = fitW, fitH
		}
		dispW = max(16, baseW*st.visualZoom)
		dispH = max(16, baseH*st.visualZoom)
	}

	ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.BgContainer).Clip().Children(func() {
		// Compact visual control bar: format/dimensions/size + zoom + background switcher.
		ui.Row(c).Padding(6, 10).Gap(6).AlignItems(ui.Center).Shrink(0).Background(tk.FillQuaternary).Children(func() {
			if format != "" {
				display.Tag(c, format, display.TagProps{Size: theme.Small}).Shrink(0)
			}
			if natW > 0 && natH > 0 {
				ui.Text(c, fmt.Sprintf("%d × %d px", int(math.Round(float64(natW))), int(math.Round(float64(natH))))).
					Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine().Shrink(0)
			}
			if sizeBytes > 0 {
				ui.Text(c, "· "+formatByteSize(sizeBytes)).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
			}
			ui.Spacer(c)

			if parseErr == "" && src != nil {
				if action.ActionIcon(c, lucide.ZoomOut(), small(locales.CodePreviewZoomOut())).Label(locales.CodePreviewZoomOut()).Clicked() {
					st.visualZoom = stepVisualZoom(st.visualZoom, fitScale, -1)
				}
				zoomLabel := locales.CodePreviewZoomFit()
				if st.visualZoom > 0 {
					zoomLabel = strconv.Itoa(int(math.Round(float64(st.visualZoom*100)))) + "%"
				}
				if action.Button(c, zoomLabel, action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
					if st.visualZoom > 0 {
						st.visualZoom = 0
					} else {
						st.visualZoom = 1.0
					}
				}
				if action.ActionIcon(c, lucide.ZoomIn(), small(locales.CodePreviewZoomIn())).Label(locales.CodePreviewZoomIn()).Clicked() {
					st.visualZoom = stepVisualZoom(st.visualZoom, fitScale, 1)
				}
			}

			m.visualBgButton(c, tk, previewBgGrid, lucide.Grid2x2(), locales.CodePreviewBgGrid())
			m.visualBgButton(c, tk, previewBgLight, lucide.Sun(), locales.CodePreviewBgLight())
			m.visualBgButton(c, tk, previewBgDark, lucide.Moon(), locales.CodePreviewBgDark())
		})
		ui.Box(c).Height(1).FillWidth().Background(tk.BorderSecondary).Shrink(0)

		if parseErr != "" || src == nil {
			msg := locales.CodePreviewImageFailed()
			if isVector {
				msg = locales.CodePreviewSVGParseFailed()
			}
			ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).Gap(6).Padding(20).Children(func() {
				ui.Icon(c, lucide.ImageOff()).FontSize(20).TextColor(tk.TextDescription)
				ui.Text(c, msg).FontSize(tk.FontSizeSM).TextColor(tk.TextSecondary)
				if parseErr != "" {
					ui.Text(c, parseErr).Font("monospace").FontSize(11).TextColor(tk.TextDescription)
				}
			})
			return
		}

		canvas := ui.ScrollBoth(c.Key(codePreviewKey("vis-scroll:"+st.fullPath))).
			TrackScroll(&st.visualScroll).
			Grow(1).Basis(0).MinWidth(0).MinHeight(0)
		switch st.visualBg {
		case previewBgLight:
			canvas.Background(ui.RGB(255, 255, 255))
		case previewBgDark:
			canvas.Background(ui.RGB(22, 24, 29))
		default:
			c1, c2 := ui.RGB(244, 246, 249), ui.RGB(230, 234, 240)
			if tk.Dark {
				c1, c2 = ui.RGB(30, 33, 40), ui.RGB(39, 43, 52)
			}
			canvas.Draw(func(p *ui.Painter, r ui.Rect) {
				drawCheckerboard(p, r, 12, c1, c2)
			})
		}
		canvas.Children(func() {
			// Center the picture when smaller than the canvas; allow full scrolling when zoomed past it.
			ui.Column(c).MinWidth(max(availW, dispW+32)).MinHeight(max(availH, dispH+32)).
				Justify(ui.Center).AlignItems(ui.Center).Padding(16).Children(func() {
				ui.Image(c, src).Size(dispW, dispH).Label(st.relPath)
			})
		})
	})
}

func (m *Model) visualBgButton(c *ui.Context, tk *theme.Tokens, bg previewCanvasBg, icon *ui.SVG, label string) {
	active := m.codePreview.visualBg == bg
	btn := ui.ButtonBase(c.Key(codePreviewKey("vis-bg:"+strconv.Itoa(int(bg))))).
		Label(label).Size(24, 24).Center().Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if active {
		btn.Background(tk.FillSecondary).TextColor(tk.Primary)
	} else {
		btn.TextColor(tk.TextDescription)
		if btn.Hovered() {
			btn.Background(tk.FillTertiary).TextColor(tk.Text)
		}
	}
	btn.Children(func() {
		ui.Icon(c, icon).FontSize(12)
	})
	if btn.Clicked() {
		m.codePreview.visualBg = bg
	}
}

func drawCheckerboard(p *ui.Painter, r ui.Rect, tile float32, c1, c2 ui.Color) {
	if r.W <= 0 || r.H <= 0 || tile <= 0 {
		return
	}
	p.Fill(r, c1, 0)
	cols := int(math.Ceil(float64(r.W / tile)))
	rows := int(math.Ceil(float64(r.H / tile)))
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			if (x+y)%2 == 0 {
				continue
			}
			cx := r.X + float32(x)*tile
			cy := r.Y + float32(y)*tile
			cw := min(tile, r.X+r.W-cx)
			ch := min(tile, r.Y+r.H-cy)
			p.Fill(ui.Rect{X: cx, Y: cy, W: cw, H: ch}, c2, 0)
		}
	}
}
