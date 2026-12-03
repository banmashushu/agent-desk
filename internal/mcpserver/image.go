package mcpserver

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxMCPImageEdge = 1280

// imageResult returns a caption plus a resized PNG image so all three engines
// (Codex, Claude, Antigravity) receive bounded vision payloads.
func imageResult(caption string, pngBytes []byte) *mcp.CallToolResult {
	scaled := downscalePNG(pngBytes, maxMCPImageEdge)
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: caption},
			&mcp.ImageContent{Data: scaled, MIMEType: "image/png"},
		},
	}
}

// downscalePNG keeps aspect ratio with both edges <= maxEdge. Non-PNG or
// already-small payloads pass through unchanged.
func downscalePNG(raw []byte, maxEdge int) []byte {
	if len(raw) == 0 || maxEdge <= 0 {
		return raw
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return raw
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxEdge && h <= maxEdge || w <= 0 || h <= 0 {
		return raw
	}
	var nw, nh int
	if w >= h {
		nw = maxEdge
		nh = max(1, h*maxEdge/w)
	} else {
		nh = maxEdge
		nw = max(1, w*maxEdge/h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	// Box/nearest sampling using pure stdlib keeps zero extra dependencies.
	for y := 0; y < nh; y++ {
		sy := b.Min.Y + (y*h)/nh
		for x := 0; x < nw; x++ {
			sx := b.Min.X + (x*w)/nw
			dst.Set(x, y, img.At(sx, sy))
		}
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, dst); err != nil {
		// Fallback to unscaled RGBA copy if encoding fails.
		var rawRGBA *image.RGBA
		if r, ok := img.(*image.RGBA); ok {
			rawRGBA = r
		} else {
			rawRGBA = image.NewRGBA(b)
			draw.Draw(rawRGBA, b, img, b.Min, draw.Src)
		}
		_ = rawRGBA
		return raw
	}
	return out.Bytes()
}
