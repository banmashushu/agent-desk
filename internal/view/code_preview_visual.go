package view

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

var visualZoomSteps = []float32{0.25, 0.5, 0.75, 1.0, 1.25, 1.5, 2.0, 3.0, 4.0, 6.0, 8.0, 12.0, 16.0}

var (
	checkerLightOnce sync.Once
	checkerLightBM   *ui.Bitmap
	checkerDarkOnce  sync.Once
	checkerDarkBM    *ui.Bitmap
)

func checkerboardBitmap(dark bool) *ui.Bitmap {
	const (
		size = 256
		tile = 16
	)
	build := func(c1, c2 color.RGBA) *ui.Bitmap {
		img := image.NewRGBA(image.Rect(0, 0, size, size))
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				col := c1
				if ((x/tile)+(y/tile))%2 == 1 {
					col = c2
				}
				img.SetRGBA(x, y, col)
			}
		}
		return ui.NewBitmap(img).Pixelated()
	}
	if dark {
		checkerDarkOnce.Do(func() {
			checkerDarkBM = build(color.RGBA{R: 30, G: 33, B: 40, A: 255}, color.RGBA{R: 39, G: 43, B: 52, A: 255})
		})
		return checkerDarkBM
	}
	checkerLightOnce.Do(func() {
		checkerLightBM = build(color.RGBA{R: 244, G: 246, B: 249, A: 255}, color.RGBA{R: 230, G: 234, B: 240, A: 255})
	})
	return checkerLightBM
}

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
	maxStep := visualZoomSteps[len(visualZoomSteps)-1]
	maxZoom := max(float32(32.0), fitScale*4.0)
	if dir > 0 {
		for _, s := range visualZoomSteps {
			if s > base+0.01 {
				return s
			}
		}
		next := float32(math.Round(float64(base*1.5)*4) / 4)
		if next <= base {
			next = base + 1
		}
		return min(next, maxZoom)
	}
	if base > maxStep*1.25 {
		next := float32(math.Round(float64(base/1.5)*4) / 4)
		if next < maxStep {
			return maxStep
		}
		return next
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
			dark := tk.Dark
			canvas.Draw(func(p *ui.Painter, r ui.Rect) {
				drawCheckerboard(p, r, dark)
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

func drawCheckerboard(p *ui.Painter, r ui.Rect, dark bool) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	bm := checkerboardBitmap(dark)
	bw, bh := bm.Size()
	if bw <= 0 || bh <= 0 {
		return
	}
	tw, th := float32(bw), float32(bh)
	for y := r.Y; y < r.Y+r.H; y += th {
		ch := min(th, r.Y+r.H-y)
		for x := r.X; x < r.X+r.W; x += tw {
			cw := min(tw, r.X+r.W-x)
			p.ImageRegion(bm, ui.Rect{W: cw, H: ch}, ui.Rect{X: x, Y: y, W: cw, H: ch}, ui.ImageOptions{})
		}
	}
}
