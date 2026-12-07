package view

import (
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
)

// chatLineHeight is how many times its size a line of the conversation is.
const chatLineHeight = 1.62

type themeKey struct {
	preset    string
	colorMode string
	density   string
	font      string
	size      float32
}

// themes are the themes made for each preset, mode, density, font, and size:
// lobe keeps every theme it makes, so each is constructed once.
var themes sync.Map // themeKey -> *theme.Config

// themeFor builds Agent Desk's default Alabaster/Ink Graphite theme for font
// and base UI font size.
func themeFor(font string, size float32) *theme.Config {
	return themeForPreset(config.ThemeDefault, font, size)
}

// themeForPreset builds Agent Desk's calibrated light and dark tokens for
// preset, font ("" for system default), and base UI font size.
func themeForPreset(preset, font string, size float32) *theme.Config {
	return themeForAppearance(config.Appearance{Theme: preset, Font: font, FontSize: size})
}

func themeForAppearance(a config.Appearance) *theme.Config {
	preset := a.EffectiveTheme()
	mode := a.EffectiveColorMode()
	density := a.EffectiveDensity()
	size := a.UISize()
	key := themeKey{preset, mode, density, a.Font, size}
	if cfg, ok := themes.Load(key); ok {
		return cfg.(*theme.Config)
	}
	light := applyDensity(resized(styleTokens(*theme.Default().Tokens(false), preset, false), size), density)
	dark := applyDensity(resized(styleTokens(*theme.Default().Tokens(true), preset, true), size), density)
	var cfg *theme.Config
	switch mode {
	case config.ColorModeLight:
		cfg = theme.NewConfig(light, light)
		cfg.Tokens(true).Dark = false
	case config.ColorModeDark:
		cfg = theme.NewConfig(dark, dark)
		cfg.Tokens(false).Dark = true
	default:
		cfg = theme.NewConfig(light, dark)
	}
	cfg.Theme(false).Font, cfg.Theme(true).Font = a.Font, a.Font
	got, _ := themes.LoadOrStore(key, cfg)
	return got.(*theme.Config)
}

func applyDensity(t theme.Tokens, density string) theme.Tokens {
	switch density {
	case config.DensityCompact:
		t.BorderRadiusXS = 3
		t.BorderRadiusSM = 5
		t.BorderRadius = 8
		t.BorderRadiusLG = 11
	case config.DensityComfortable:
		t.BorderRadiusXS = 5
		t.BorderRadiusSM = 8
		t.BorderRadius = 12
		t.BorderRadiusLG = 16
	}
	return t
}

// styleTokens refines the default Lobe tokens into crisp 3-tier architectural
// surfaces (Canvas -> Sheet -> Elevated Control) with hairline borders and a
// deliberate brand accent.
func styleTokens(t theme.Tokens, preset string, dark bool) theme.Tokens {
	// Consistent crisp radii for a cohesive native desktop feel.
	t.BorderRadiusXS = 4
	t.BorderRadiusSM = 7
	t.BorderRadius = 10
	t.BorderRadiusLG = 14

	switch preset {
	case config.ThemePaper:
		if dark {
			// Warm Espresso Ink (deep charcoal-umber, easy on eyes for long reading)
			t.BgBase = ui.RGB(20, 19, 17)
			t.BgLayout = ui.RGB(22, 21, 19)
			t.BgContainer = ui.RGB(30, 28, 25)
			t.BgContainerSecondary = ui.RGB(37, 35, 31)
			t.BgElevated = ui.RGB(42, 39, 35)
			t.Border = ui.RGBA(255, 248, 235, 0.10)
			t.BorderSecondary = ui.RGBA(255, 248, 235, 0.06)
			t.FillQuaternary = ui.RGBA(255, 248, 235, 0.04)
			t.FillTertiary = ui.RGBA(255, 248, 235, 0.07)
			t.FillSecondary = ui.RGBA(255, 248, 235, 0.11)
			t.Text = ui.RGB(244, 240, 232)
			t.TextHeading = ui.RGB(250, 247, 241)
			t.TextSecondary = ui.RGB(196, 189, 177)
			t.TextDescription = ui.RGB(149, 141, 129)
			t.TextTertiary = ui.RGB(115, 108, 97)
			t.Primary = ui.RGB(45, 212, 191)
			t.PrimaryHover = ui.RGB(94, 234, 212)
			t.PrimaryActive = ui.RGB(20, 184, 166)
			t.PrimaryBg = ui.RGBA(45, 212, 191, 0.14)
			t.PrimaryBorder = ui.RGBA(45, 212, 191, 0.35)
			t.PrimaryText = ui.RGB(94, 234, 212)
		} else {
			// Warm Paper (editorial off-white stone + crisp deep pine teal)
			t.BgBase = ui.RGB(244, 241, 235)
			t.BgLayout = ui.RGB(243, 240, 234)
			t.BgContainer = ui.RGB(253, 252, 249)
			t.BgContainerSecondary = ui.RGB(247, 244, 238)
			t.BgElevated = ui.RGB(255, 254, 252)
			t.Border = ui.RGBA(44, 37, 28, 0.10)
			t.BorderSecondary = ui.RGBA(44, 37, 28, 0.06)
			t.FillQuaternary = ui.RGBA(44, 37, 28, 0.03)
			t.FillTertiary = ui.RGBA(44, 37, 28, 0.055)
			t.FillSecondary = ui.RGBA(44, 37, 28, 0.085)
			t.Text = ui.RGB(28, 25, 23)
			t.TextHeading = ui.RGB(20, 18, 16)
			t.TextSecondary = ui.RGB(82, 75, 67)
			t.TextDescription = ui.RGB(115, 107, 97)
			t.TextTertiary = ui.RGB(154, 145, 134)
			t.Primary = ui.RGB(15, 118, 110)
			t.PrimaryHover = ui.RGB(13, 148, 136)
			t.PrimaryActive = ui.RGB(17, 94, 89)
			t.PrimaryBg = ui.RGBA(15, 118, 110, 0.09)
			t.PrimaryBorder = ui.RGBA(15, 118, 110, 0.28)
			t.PrimaryText = ui.RGB(15, 118, 110)
		}
		return t

	case config.ThemeSlate:
		if dark {
			// Deep Ocean Slate (marine ink + electric sky accent)
			t.BgBase = ui.RGB(13, 18, 28)
			t.BgLayout = ui.RGB(15, 21, 32)
			t.BgContainer = ui.RGB(22, 30, 44)
			t.BgContainerSecondary = ui.RGB(28, 38, 55)
			t.BgElevated = ui.RGB(32, 43, 62)
			t.Border = ui.RGBA(203, 213, 225, 0.11)
			t.BorderSecondary = ui.RGBA(203, 213, 225, 0.065)
			t.FillQuaternary = ui.RGBA(203, 213, 225, 0.04)
			t.FillTertiary = ui.RGBA(203, 213, 225, 0.075)
			t.FillSecondary = ui.RGBA(203, 213, 225, 0.12)
			t.Text = ui.RGB(241, 245, 249)
			t.TextHeading = ui.RGB(248, 250, 252)
			t.TextSecondary = ui.RGB(178, 192, 212)
			t.TextDescription = ui.RGB(132, 150, 176)
			t.TextTertiary = ui.RGB(94, 111, 136)
			t.Primary = ui.RGB(56, 189, 248)
			t.PrimaryHover = ui.RGB(125, 211, 252)
			t.PrimaryActive = ui.RGB(14, 165, 233)
			t.PrimaryBg = ui.RGBA(56, 189, 248, 0.14)
			t.PrimaryBorder = ui.RGBA(56, 189, 248, 0.35)
			t.PrimaryText = ui.RGB(125, 211, 252)
		} else {
			// Cool Mineral Slate (architectural mist + deep indigo-cobalt)
			t.BgBase = ui.RGB(238, 242, 247)
			t.BgLayout = ui.RGB(238, 242, 247)
			t.BgContainer = ui.RGB(252, 253, 255)
			t.BgContainerSecondary = ui.RGB(243, 246, 251)
			t.BgElevated = ui.RGB(255, 255, 255)
			t.Border = ui.RGBA(15, 23, 42, 0.10)
			t.BorderSecondary = ui.RGBA(15, 23, 42, 0.06)
			t.FillQuaternary = ui.RGBA(15, 23, 42, 0.032)
			t.FillTertiary = ui.RGBA(15, 23, 42, 0.06)
			t.FillSecondary = ui.RGBA(15, 23, 42, 0.095)
			t.Text = ui.RGB(15, 23, 42)
			t.TextHeading = ui.RGB(9, 15, 30)
			t.TextSecondary = ui.RGB(64, 79, 102)
			t.TextDescription = ui.RGB(99, 115, 139)
			t.TextTertiary = ui.RGB(141, 156, 177)
			t.Primary = ui.RGB(37, 99, 235)
			t.PrimaryHover = ui.RGB(29, 78, 216)
			t.PrimaryActive = ui.RGB(30, 64, 175)
			t.PrimaryBg = ui.RGBA(37, 99, 235, 0.09)
			t.PrimaryBorder = ui.RGBA(37, 99, 235, 0.28)
			t.PrimaryText = ui.RGB(37, 99, 235)
		}
		return t
	}

	// Default: Architectural Alabaster (Light) / Ink Graphite (Dark)
	if dark {
		t.BgBase = ui.RGB(16, 18, 22)
		t.BgLayout = ui.RGB(17, 19, 24)
		t.BgContainer = ui.RGB(24, 27, 34)
		t.BgContainerSecondary = ui.RGB(30, 34, 43)
		t.BgElevated = ui.RGB(34, 38, 48)
		t.Border = ui.RGBA(255, 255, 255, 0.095)
		t.BorderSecondary = ui.RGBA(255, 255, 255, 0.06)
		t.FillQuaternary = ui.RGBA(255, 255, 255, 0.038)
		t.FillTertiary = ui.RGBA(255, 255, 255, 0.068)
		t.FillSecondary = ui.RGBA(255, 255, 255, 0.105)
		t.Text = ui.RGB(238, 242, 246)
		t.TextHeading = ui.RGB(248, 250, 252)
		t.TextSecondary = ui.RGB(176, 186, 201)
		t.TextDescription = ui.RGB(132, 146, 166)
		t.TextTertiary = ui.RGB(94, 106, 125)
		t.Primary = ui.RGB(79, 139, 255)
		t.PrimaryHover = ui.RGB(107, 160, 255)
		t.PrimaryActive = ui.RGB(59, 122, 242)
		t.PrimaryBg = ui.RGBA(79, 139, 255, 0.14)
		t.PrimaryBorder = ui.RGBA(79, 139, 255, 0.34)
		t.PrimaryText = ui.RGB(115, 167, 255)
	} else {
		t.BgBase = ui.RGB(243, 245, 248)
		t.BgLayout = ui.RGB(243, 245, 248)
		t.BgContainer = ui.RGB(255, 255, 255)
		t.BgContainerSecondary = ui.RGB(248, 249, 251)
		t.BgElevated = ui.RGB(255, 255, 255)
		t.Border = ui.RGBA(15, 23, 42, 0.09)
		t.BorderSecondary = ui.RGBA(15, 23, 42, 0.058)
		t.FillQuaternary = ui.RGBA(15, 23, 42, 0.03)
		t.FillTertiary = ui.RGBA(15, 23, 42, 0.055)
		t.FillSecondary = ui.RGBA(15, 23, 42, 0.085)
		t.Text = ui.RGB(15, 23, 42)
		t.TextHeading = ui.RGB(10, 16, 30)
		t.TextSecondary = ui.RGB(71, 85, 105)
		t.TextDescription = ui.RGB(100, 116, 139)
		t.TextTertiary = ui.RGB(148, 163, 184)
		t.Primary = ui.RGB(37, 99, 235)
		t.PrimaryHover = ui.RGB(29, 78, 216)
		t.PrimaryActive = ui.RGB(30, 64, 175)
		t.PrimaryBg = ui.RGBA(37, 99, 235, 0.085)
		t.PrimaryBorder = ui.RGBA(37, 99, 235, 0.26)
		t.PrimaryText = ui.RGB(37, 99, 235)
	}
	return t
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

// appearance is how the user set the window's surfaces and text to look.
func (m *Model) appearance() config.Appearance {
	if m.settings.hooks == nil || m.settings.hooks.Store == nil {
		return config.Appearance{}
	}
	return m.settings.hooks.Store.Get().Appearance
}

// appearanceTheme is the theme of the interface, as set.
func (m *Model) appearanceTheme() *theme.Config {
	return themeForAppearance(m.appearance())
}

// chatSize is the size of the conversation's text, as set.
func (m *Model) chatSize() float32 { return m.appearance().ChatSize() }
