package view

import (
	"hash/fnv"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
)

// Brand SVG marks for each built-in coding agent provider (24x24 viewBox, currentColor).
var (
	// Claude starburst mark (Anthropic).
	claudeGlyph = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" d="M12 2.2c.55 0 1 .45 1 1v5.1l3.6-3.6a1 1 0 111.41 1.41l-3.6 3.6h5.1a1 1 0 110 2h-5.1l3.6 3.6a1 1 0 11-1.41 1.41l-3.6-3.6v5.1a1 1 0 11-2 0v-5.1l-3.6 3.6a1 1 0 11-1.41-1.41l3.6-3.6H4.49a1 1 0 110-2h5.1l-3.6-3.6a1 1 0 011.41-1.41l3.6 3.6V3.2c0-.55.45-1 1-1z"/><circle cx="12" cy="12" r="2.2" fill="currentColor"/></svg>`))

	// OpenAI / Codex hexagonal knot mark.
	codexGlyph = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" d="M22.28 9.82a5.98 5.98 0 00-.52-4.91 6.05 6.05 0 00-6.51-2.9A6.07 6.07 0 004.98 4.18a5.98 5.98 0 00-4 2.9 6.05 6.05 0 00.74 7.1 5.98 5.98 0 00.51 4.91 6.05 6.05 0 006.51 2.9A5.98 5.98 0 0013.26 24a6.06 6.06 0 005.77-4.21 5.99 5.99 0 004-2.9 6.06 6.06 0 00-.75-7.07zM13.26 22.43a4.48 4.48 0 01-2.88-1.04l.14-.08 4.78-2.76a.8.8 0 00.39-.68v-6.74l2.02 1.17a.07.07 0 01.04.05v5.58a4.5 4.5 0 01-4.49 4.5zM3.6 18.3a4.47 4.47 0 01-.53-3.01l.14.09 4.78 2.75a.77.77 0 00.78 0l5.84-3.37v2.33a.08.08 0 01-.03.06l-4.84 2.79a4.5 4.5 0 01-6.14-1.64zM2.34 7.9a4.49 4.49 0 012.37-1.97V11.6a.77.77 0 00.39.68l5.81 3.35-2.02 1.17a.08.08 0 01-.07 0l-4.83-2.79A4.5 4.5 0 012.34 7.9zm16.6 3.86L13.1 8.36l2.02-1.16a.08.08 0 01.07 0l4.83 2.79a4.49 4.49 0 01-.68 8.1v-5.67a.79.79 0 00-.4-.66zm2.01-3.02l-.14-.09-4.77-2.78a.78.78 0 00-.79 0L9.41 9.23V6.9a.07.07 0 01.03-.06l4.83-2.79a4.5 4.5 0 016.68 4.66zM8.31 12.86l-2.02-1.16a.08.08 0 01-.04-.06V6.07a4.5 4.5 0 017.38-3.45l-.14.08-4.78 2.76a.8.8 0 00-.39.68l-.01 6.72zm1.1-2.37l2.6-1.5 2.6 1.5v3l-2.6 1.5-2.6-1.5v-3z"/></svg>`))

	// Antigravity floating arch / delta A mark.
	antigravityGlyph = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" d="M12 2.4c.72 0 1.38.4 1.72 1.04l7.45 14.32c.56 1.08-.49 2.28-1.63 1.86-2.55-.94-4.73-2.66-7.54-2.66s-4.99 1.72-7.54 2.66c-1.14.42-2.19-.78-1.63-1.86L10.28 3.44A1.94 1.94 0 0112 2.4zm0 5.15L7.95 15.2c1.28-.35 2.6-.6 4.05-.6s2.77.25 4.05.6L12 7.55z"/></svg>`))
)

var dynamicProviderPalette = [][3]uint8{
	{99, 102, 241},  // Indigo
	{16, 185, 129},  // Emerald
	{59, 130, 246},  // Blue
	{245, 158, 11},  // Amber
	{139, 92, 246},  // Violet
	{6, 182, 212},   // Cyan
	{236, 72, 153},  // Pink
	{249, 115, 22},  // Orange
	{20, 184, 166},  // Teal
}

func providerGlyph(p agent.Provider) *ui.SVG {
	switch p {
	case agent.Claude:
		return claudeGlyph
	case agent.Codex:
		return codexGlyph
	case agent.Antigravity:
		return antigravityGlyph
	default:
		return nil
	}
}

func providerColors(tk *theme.Tokens, p agent.Provider) (bg, fg ui.Color) {
	switch p {
	case agent.Claude:
		if tk.Dark {
			return ui.RGBA(217, 119, 87, 0.22), ui.RGB(235, 138, 105)
		}
		return ui.RGBA(217, 119, 87, 0.14), ui.RGB(204, 102, 68)
	case agent.Antigravity:
		if tk.Dark {
			return ui.RGBA(66, 133, 244, 0.24), ui.RGB(118, 171, 255)
		}
		return ui.RGBA(66, 133, 244, 0.14), ui.RGB(43, 111, 224)
	case agent.Codex:
		if tk.Dark {
			return ui.RGBA(255, 255, 255, 0.12), ui.RGB(240, 240, 240)
		}
		return ui.RGBA(16, 16, 16, 0.08), ui.RGB(24, 24, 24)
	default:
		r, g, b := dynamicProviderRGB(p)
		if tk.Dark {
			return ui.RGBA(r, g, b, 0.24), ui.RGB(lightenChan(r), lightenChan(g), lightenChan(b))
		}
		return ui.RGBA(r, g, b, 0.14), ui.RGB(darkenChan(r), darkenChan(g), darkenChan(b))
	}
}

func dynamicProviderRGB(p agent.Provider) (uint8, uint8, uint8) {
	if info, ok := agent.LookupProviderInfo(p); ok && info.AccentHex != "" {
		if r, g, b, ok := parseHexRGB(info.AccentHex); ok {
			return r, g, b
		}
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(p))
	rgb := dynamicProviderPalette[int(h.Sum32())%len(dynamicProviderPalette)]
	return rgb[0], rgb[1], rgb[2]
}

func parseHexRGB(hex string) (uint8, uint8, uint8, bool) {
	hex = strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(hex) != 6 {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return uint8(v >> 16), uint8((v >> 8) & 0xff), uint8(v & 0xff), true
}

func lightenChan(v uint8) uint8 {
	return uint8(min(255, int(v)+(255-int(v))/3))
}

func darkenChan(v uint8) uint8 {
	return uint8(int(v) * 82 / 100)
}

func providerMonogram(p agent.Provider) string {
	name := strings.TrimSpace(providerName(p))
	if name == "" {
		return "AI"
	}
	words := strings.FieldsFunc(name, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_'
	})
	if len(words) >= 2 {
		r1 := []rune(words[0])
		r2 := []rune(words[1])
		if len(r1) > 0 && len(r2) > 0 {
			return strings.ToUpper(string([]rune{r1[0], r2[0]}))
		}
	}
	// Pick CamelCase initials if present (e.g. "ZCode" -> "ZC", "OpenCode" -> "OC").
	runes := []rune(name)
	var uppers []rune
	for _, r := range runes {
		if unicode.IsUpper(r) {
			uppers = append(uppers, r)
		}
	}
	if len(uppers) >= 2 {
		return string(uppers[:2])
	}
	if len(runes) >= 2 {
		return strings.ToUpper(string(runes[:2]))
	}
	return strings.ToUpper(string(runes))
}

func statusDotColor(tk *theme.Tokens, st agent.Status) (ui.Color, bool) {
	switch st {
	case agent.StatusWorking:
		return tk.Primary, true
	case agent.StatusWaiting:
		return tk.WarningText, true
	case agent.StatusFailed, agent.StatusInterrupted:
		return tk.ErrorText, true
	case agent.StatusDone:
		return tk.SuccessText, true
	default:
		return ui.Color{}, false
	}
}

// providerAvatar renders a crisp, consistent brand icon badge for built-in
// providers (Claude, Codex, Antigravity) or a 2-letter monogram badge for any
// auto-discovered or custom agent, with an optional status dot in the corner.
func providerAvatar(c *ui.Context, tk *theme.Tokens, p agent.Provider, st agent.Status, size float32) {
	bg, fg := providerColors(tk, p)
	iconSize := size * 0.58
	radius := size * 0.28
	ui.Box(c).Label(providerName(p)).Size(size, size).Shrink(0).Radius(radius).
		Background(bg).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		if glyph := providerGlyph(p); glyph != nil {
			ui.Icon(c, glyph).FontSize(iconSize).TextColor(fg)
		} else {
			ui.Text(c, providerMonogram(p)).FontSize(max(float32(9), size*0.38)).FontWeight(700).
				TextColor(fg).SingleLine()
		}
		if dot, ok := statusDotColor(tk, st); ok {
			dotSize := max(float32(7), size*0.28)
			ui.Box(c).Absolute().Right(-1).Bottom(-1).Size(dotSize, dotSize).
				Radius(dotSize/2).Background(dot).Border(1.5, tk.BgContainer)
		}
	})
}
