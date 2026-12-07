package config

import (
	"errors"
	"strings"
	"unicode"
)

// The sizes of text, in DIPs. The defaults are those of Claude's desktop
// app: 14 in the interface, 16 in the conversation.
const (
	DefaultFontSize     = 14
	DefaultChatFontSize = 16
	MinFontSize         = 11
	MaxFontSize         = 22
	maxFontName         = 100

	// Theme presets for Agent Desk's surface & accent palette.
	ThemeDefault = ""         // Alabaster (light) / Ink Graphite (dark)
	ThemePaper   = "paper"    // Warm Paper (light) / Warm Espresso Ink (dark)
	ThemeSlate   = "slate"    // Cool Mineral (light) / Deep Ocean Slate (dark)

	// ColorMode overrides OS light/dark detection when set.
	ColorModeSystem = ""
	ColorModeLight  = "light"
	ColorModeDark   = "dark"

	// Density adjusts surface radii and chrome compactness.
	DensityDefault     = ""
	DensityCompact     = "compact"
	DensityComfortable = "comfortable"
)

// ErrBadFont is returned for a font family no font could be named.
var ErrBadFont = errors.New("config: the font name is not a font's")

// Appearance is how the window's surfaces and text look.
type Appearance struct {
	// Theme selects the color palette preset ("" = Alabaster/Ink Graphite,
	// "paper" = Warm Paper, "slate" = Ocean Slate).
	Theme string `json:"theme,omitempty"`
	// ColorMode selects system-auto (""), "light", or "dark".
	ColorMode string `json:"colorMode,omitempty"`
	// Density selects default (""), "compact", or "comfortable".
	Density string `json:"density,omitempty"`
	// Font is the family of the interface's text, "" for the system's.
	Font string `json:"font,omitempty"`
	// FontSize is the size of the interface's text, and ChatFontSize that
	// of the conversation: replies, messages and the composer; 0 is the
	// default.
	FontSize     float32 `json:"fontSize,omitempty"`
	ChatFontSize float32 `json:"chatFontSize,omitempty"`
}

// EffectiveTheme normalizes unknown theme names to ThemeDefault.
func (a Appearance) EffectiveTheme() string {
	switch a.Theme {
	case ThemePaper, ThemeSlate:
		return a.Theme
	default:
		return ThemeDefault
	}
}

// EffectiveColorMode normalizes unknown modes to ColorModeSystem.
func (a Appearance) EffectiveColorMode() string {
	switch a.ColorMode {
	case ColorModeLight, ColorModeDark:
		return a.ColorMode
	default:
		return ColorModeSystem
	}
}

// EffectiveDensity normalizes unknown density values to DensityDefault.
func (a Appearance) EffectiveDensity() string {
	switch a.Density {
	case DensityCompact, DensityComfortable:
		return a.Density
	default:
		return DensityDefault
	}
}

// UISize is the interface's text size, within bounds.
func (a Appearance) UISize() float32 { return sizeOr(a.FontSize, DefaultFontSize) }

// ChatSize is the conversation's text size, within bounds.
func (a Appearance) ChatSize() float32 { return sizeOr(a.ChatFontSize, DefaultChatFontSize) }

func sizeOr(size, fallback float32) float32 {
	if size == 0 {
		return fallback
	}
	return min(max(size, MinFontSize), MaxFontSize)
}

// check refuses a font name that names no font: too long, or with
// control characters.
func (a Appearance) check() error {
	if len(a.Font) > maxFontName || strings.IndexFunc(a.Font, unicode.IsControl) >= 0 {
		return ErrBadFont
	}
	return nil
}
