package view

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestTheDefaultAppearanceBuildsCachedThemePresets(t *testing.T) {
	def := themeFor("", config.DefaultFontSize)
	if def == nil || themeFor("", config.DefaultFontSize) != def {
		t.Fatal("the default look was not cached")
	}
	paper := themeForPreset(config.ThemePaper, "", config.DefaultFontSize)
	slate := themeForPreset(config.ThemeSlate, "", config.DefaultFontSize)
	if paper == def || slate == def || paper == slate {
		t.Fatal("expected distinct cached theme configs per preset")
	}
	if def.Tokens(false).BgLayout == def.Tokens(false).BgContainer {
		t.Fatal("expected light surface separation between BgLayout and BgContainer")
	}
	if def.Tokens(true).BgLayout == def.Tokens(true).BgContainer {
		t.Fatal("expected dark surface separation between BgLayout and BgContainer")
	}
}

func TestAnAppearanceMakesItsThemeOnce(t *testing.T) {
	cfg := themeFor("Helvetica Neue", 15)
	if themeFor("Helvetica Neue", 15) != cfg {
		t.Fatal("the same look made a second theme")
	}
	for _, dark := range []bool{false, true} {
		th, tk := cfg.Theme(dark), cfg.Tokens(dark)
		def := theme.Default().Tokens(dark)
		if th.Font != "Helvetica Neue" || th.FontSize != 15 || tk.FontSize != 15 {
			t.Fatalf("dark %v: font %q, size %v / %v", dark, th.Font, th.FontSize, tk.FontSize)
		}
		if tk.FontSizeSM != def.FontSizeSM+1 || tk.FontSizeLG != def.FontSizeLG+1 {
			t.Fatalf("dark %v: sizes do not keep their steps: sm %v, lg %v", dark, tk.FontSizeSM, tk.FontSizeLG)
		}
	}
}

func TestTheModelReadsItsAppearanceFromTheSettings(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(newFakeCore())
	if m.chatSize() != config.DefaultChatFontSize {
		t.Fatalf("chat size without settings = %v", m.chatSize())
	}
	m.UseSettings(Settings{Store: store})
	st := store.Get()
	st.Appearance = config.Appearance{Font: "Avenir", FontSize: 13, ChatFontSize: 18}
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}
	if m.chatSize() != 18 || m.appearanceTheme() != themeFor("Avenir", 13) {
		t.Fatalf("chat size %v", m.chatSize())
	}
}

func TestTheSettingsChooseTheConversationsSize(t *testing.T) {
	r := newSettingsRig(t)
	tt := openSettingsPage(t, r)
	for _, want := range []string{locales.SettingsAppearance(), locales.SettingsFont(), locales.SettingsFontSystem(),
		locales.SettingsSizeDefault("14"), locales.SettingsSizeDefault("16")} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q", want)
		}
	}
	if err := tt.Click(locales.SettingsSizeDefault("16")); err != nil { // the select shows its choice
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	clickLastNamed(t, tt, "18")
	tt.Advance(time.Second)
	if got := r.store.Get().Appearance; got.ChatFontSize != 18 || got.FontSize != 0 || got.Font != "" {
		t.Fatalf("appearance = %+v", got)
	}
	if r.m.chatSize() != 18 {
		t.Fatalf("chat size = %v", r.m.chatSize())
	}
}

func TestSizeChoicesKeepTheDefaultAsZero(t *testing.T) {
	if sizeOf("16", config.DefaultChatFontSize) != 0 || sizeOf("13", config.DefaultChatFontSize) != 13 || sizeOf("x", 14) != 0 {
		t.Fatal("sizeOf")
	}
	opts := sizeOptions(config.DefaultFontSize)
	if len(opts) != config.MaxFontSize-config.MinFontSize+1 || opts[config.DefaultFontSize-config.MinFontSize].Label != locales.SettingsSizeDefault("14") {
		t.Fatalf("options = %+v", opts)
	}
	if got := fontOptions("Gone Font"); got[0].Value != "" || got[len(got)-1].Value != "Gone Font" {
		t.Fatalf("a chosen font no longer installed is not offered: %v", got[len(got)-1])
	}
}
