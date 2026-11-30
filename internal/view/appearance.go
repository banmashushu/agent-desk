package view

import (
	"sync"

	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
)

// chatLineHeight is how many times its size a line of the conversation is.
const chatLineHeight = 1.6

type themeKey struct {
	font string
	size float32
}

// themes are the themes made for each font and size: lobe keeps every
// theme it makes, so each is made once.
var themes sync.Map // themeKey -> *theme.Config

// themeFor is lobe's theme with the interface's text in font, "" for the
// system's, at size, its other sizes keeping their steps from it.
func themeFor(font string, size float32) *theme.Config {
	if font == "" && size == config.DefaultFontSize {
		return theme.Default()
	}
	key := themeKey{font, size}
	if cfg, ok := themes.Load(key); ok {
		return cfg.(*theme.Config)
	}
	light, dark := *theme.Default().Tokens(false), *theme.Default().Tokens(true)
	cfg := theme.NewConfig(resized(light, size), resized(dark, size))
	cfg.Theme(false).Font, cfg.Theme(true).Font = font, font
	got, _ := themes.LoadOrStore(key, cfg)
	return got.(*theme.Config)
}

// resized is t with its text sizes moved by as much as its base size moves
// to size.
func resized(t theme.Tokens, size float32) theme.Tokens {
	d := size - t.FontSize
	t.FontSize, t.FontSizeSM, t.FontSizeLG, t.FontSizeXL = size, t.FontSizeSM+d, t.FontSizeLG+d, t.FontSizeXL+d
	t.FontSizeHeading1 += d
	t.FontSizeHeading2 += d
	t.FontSizeHeading3 += d
	t.FontSizeHeading4 += d
	t.FontSizeHeading5 += d
	return t
}

// appearance is how the user set the window's text to look.
func (m *Model) appearance() config.Appearance {
	if m.settings.hooks == nil || m.settings.hooks.Store == nil {
		return config.Appearance{}
	}
	return m.settings.hooks.Store.Get().Appearance
}

// appearanceTheme is the theme of the interface's text, as set.
func (m *Model) appearanceTheme() *theme.Config {
	a := m.appearance()
	return themeFor(a.Font, a.UISize())
}

// chatSize is the size of the conversation's text, as set.
func (m *Model) chatSize() float32 { return m.appearance().ChatSize() }
