//go:build ignore

// icongen draws resources/icon.png: two agents' speech bubbles, one
// answering the other, on a dark desk. Run it from the module's root:
//
//	go run internal/tools/icongen/main.go
package main

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"math"
	"os"

	"golang.org/x/image/vector"
)

const size = 1024

// k places the control points of a cubic Bézier that follows a quarter
// circle.
const k = 0.5523

type pt struct{ x, y float32 }

func roundRect(r *vector.Rasterizer, x, y, w, h, rad float32) {
	c := rad * k
	r.MoveTo(x+rad, y)
	r.LineTo(x+w-rad, y)
	r.CubeTo(x+w-rad+c, y, x+w, y+rad-c, x+w, y+rad)
	r.LineTo(x+w, y+h-rad)
	r.CubeTo(x+w, y+h-rad+c, x+w-rad+c, y+h, x+w-rad, y+h)
	r.LineTo(x+rad, y+h)
	r.CubeTo(x+rad-c, y+h, x, y+h-rad+c, x, y+h-rad)
	r.LineTo(x, y+rad)
	r.CubeTo(x, y+rad-c, x+rad-c, y, x+rad, y)
	r.ClosePath()
}

func circle(r *vector.Rasterizer, cx, cy, rad float32) {
	c := rad * k
	r.MoveTo(cx+rad, cy)
	r.CubeTo(cx+rad, cy+c, cx+c, cy+rad, cx, cy+rad)
	r.CubeTo(cx-c, cy+rad, cx-rad, cy+c, cx-rad, cy)
	r.CubeTo(cx-rad, cy-c, cx-c, cy-rad, cx, cy-rad)
	r.CubeTo(cx+c, cy-rad, cx+rad, cy-c, cx+rad, cy)
	r.ClosePath()
}

func triangle(r *vector.Rasterizer, a, b, c pt) {
	r.MoveTo(a.x, a.y)
	r.LineTo(b.x, b.y)
	r.LineTo(c.x, c.y)
	r.ClosePath()
}

// gradient is a linear gradient from top-left to bottom-right.
type gradient struct{ from, to color.RGBA }

func (g gradient) ColorModel() color.Model { return color.RGBAModel }
func (g gradient) Bounds() image.Rectangle { return image.Rect(0, 0, size, size) }
func (g gradient) At(x, y int) color.Color {
	t := float64(x+y) / float64(2*size)
	mix := func(a, b uint8) uint8 { return uint8(math.Round(float64(a) + (float64(b)-float64(a))*t)) }
	return color.RGBA{mix(g.from.R, g.to.R), mix(g.from.G, g.to.G), mix(g.from.B, g.to.B), 255}
}

func paint(dst *image.RGBA, src image.Image, shape func(r *vector.Rasterizer)) {
	r := vector.NewRasterizer(size, size)
	r.DrawOp = draw.Over
	shape(r)
	r.Draw(dst, dst.Bounds(), src, image.Point{})
}

func solid(c color.RGBA) image.Image { return image.NewUniform(c) }

// bubble is a speech bubble with its tail at the bottom, on the left or
// the right.
func bubble(x, y, w, h, grow float32, right bool) func(r *vector.Rasterizer) {
	return func(r *vector.Rasterizer) {
		roundRect(r, x-grow, y-grow, w+2*grow, h+2*grow, 96+grow)
		if right {
			triangle(r, pt{x + w - 170 - grow, y + h - 20}, pt{x + w - 60 + grow, y + h - 20}, pt{x + w - 40 + grow, y + h + 90 + grow})
		} else {
			triangle(r, pt{x + 60 - grow, y + h - 20}, pt{x + 170 + grow, y + h - 20}, pt{x + 40 - grow, y + h + 90 + grow})
		}
	}
}

func main() {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	desk := gradient{color.RGBA{0x2a, 0x30, 0x44, 255}, color.RGBA{0x14, 0x17, 0x22, 255}}
	paint(img, desk, func(r *vector.Rasterizer) { roundRect(r, 100, 100, 824, 824, 186) })

	cool := gradient{color.RGBA{0x6e, 0x9c, 0xff, 255}, color.RGBA{0x45, 0x6f, 0xf0, 255}}
	warm := gradient{color.RGBA{0xff, 0xa0, 0x72, 255}, color.RGBA{0xf0, 0x6e, 0x4a, 255}}
	paint(img, cool, bubble(222, 250, 440, 330, 0, false))
	// A ring of the desk's color sets the answer apart from the question.
	paint(img, solid(color.RGBA{0x1d, 0x21, 0x2f, 255}), bubble(362, 440, 440, 330, 22, true))
	paint(img, warm, bubble(362, 440, 440, 330, 0, true))
	white := solid(color.RGBA{0xff, 0xff, 0xff, 0xff})
	for i := range 3 {
		paint(img, white, func(r *vector.Rasterizer) { circle(r, 482+float32(i)*100, 605, 34) })
	}

	f, err := os.Create("resources/icon.png")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		log.Fatal(err)
	}
}
