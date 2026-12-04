package view

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

// appearanceSettings choose the interface's font and the sizes of its
// text and of the conversation's; each takes hold at once.
func (m *Model) appearanceSettings(c *ui.Context, tk *theme.Tokens) {
	cur := m.settings.hooks.Store.Get()
	next := cur.Appearance
	preset := next.EffectiveTheme()
	font := next.Font
	uiSize := strconv.Itoa(int(next.UISize()))
	chat := strconv.Itoa(int(next.ChatSize()))
	settingsSection(c, tk, locales.SettingsAppearance(), func() {
		settingRow(c, tk, locales.SettingsTheme(), locales.SettingsThemeDesc(), func() {
			selectBox(c, &preset, themePresetOptions(), locales.SettingsTheme())
		})
		settingRow(c, tk, locales.SettingsFont(), locales.SettingsFontDesc(), func() {
			selectBox(c, &font, fontOptions(font), locales.SettingsFont())
		})
		settingRow(c, tk, locales.SettingsFontSize(), locales.SettingsFontSizeDesc(), func() {
			selectBox(c, &uiSize, sizeOptions(config.DefaultFontSize), locales.SettingsFontSize())
		})
		settingRow(c, tk, locales.SettingsChatFontSize(), locales.SettingsChatFontSizeDesc(), func() {
			selectBox(c, &chat, sizeOptions(config.DefaultChatFontSize), locales.SettingsChatFontSize())
		})
	})
	next.Theme = preset
	next.Font = font
	next.FontSize = sizeOf(uiSize, config.DefaultFontSize)
	next.ChatFontSize = sizeOf(chat, config.DefaultChatFontSize)
	if next != cur.Appearance {
		cur.Appearance = next
		m.saveChoices(cur)
	}
}

func themePresetOptions() []field.SelectOption {
	return []field.SelectOption{
		{Value: config.ThemeDefault, Label: locales.SettingsThemeDefault()},
		{Value: config.ThemePaper, Label: locales.SettingsThemePaper()},
		{Value: config.ThemeSlate, Label: locales.SettingsThemeSlate()},
	}
}

func selectBox(c *ui.Context, value *string, options []field.SelectOption, label string) {
	ui.Box(c).Width(200).Children(func() {
		field.Select(c, value, field.SelectProps{Options: options}).Label(label)
	})
}

// fontOptions are the system's default and every font family installed,
// with the one chosen, though gone since.
func fontOptions(chosen string) []field.SelectOption {
	out := []field.SelectOption{{Value: "", Label: locales.SettingsFontSystem()}}
	found := chosen == ""
	for _, f := range ui.FontFamilies() {
		out = append(out, field.SelectOption{Value: f.Name, Label: f.Name})
		found = found || f.Name == chosen
	}
	if !found {
		out = append(out, field.SelectOption{Value: chosen, Label: chosen})
	}
	return out
}

// sizeOptions are the sizes text may take, the default marked.
func sizeOptions(def int) []field.SelectOption {
	var out []field.SelectOption
	for size := config.MinFontSize; size <= config.MaxFontSize; size++ {
		label := strconv.Itoa(size)
		if size == def {
			label = locales.SettingsSizeDefault(label)
		}
		out = append(out, field.SelectOption{Value: strconv.Itoa(size), Label: label})
	}
	return out
}

// sizeOf is the size a choice names, 0 (the default) for the default's.
func sizeOf(choice string, def int) float32 {
	n, err := strconv.Atoi(choice)
	if err != nil || n == def {
		return 0
	}
	return float32(n)
}
