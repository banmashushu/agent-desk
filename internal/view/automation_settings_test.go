package view

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestAutomationSettingsAndEmergencyStopPill(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	model := NewModel(newFakeCore())
	model.background = func(f func()) { f() }
	model.post = func(f func()) { f() }
	model.UseSettings(Settings{
		Store:     store,
		Locale:    func() string { return "" },
		SetLocale: func(string) {},
		Automation: AutomationHooks{
			CheckPermissions: func() ComputerPerms {
				return ComputerPerms{Supported: true, ScreenRecording: true, Accessibility: false}
			},
			EmergencyStop: func() { stopped = true },
		},
	})

	tt := ui.NewTester(model.Root, 1280, 3200)

	// Titlebar Emergency Stop pill shows when Computer Use is active and triggers callback on click.
	model.SetComputerControlActive(true, "com.apple.Notes")
	tt.Frame()
	pillLabel := locales.ComputerControlActive("com.apple.Notes")
	if _, ok := tt.Find(pillLabel); !ok {
		t.Fatalf("expected titlebar emergency stop pill %q", pillLabel)
	}
	if err := tt.Click(pillLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !stopped {
		t.Fatalf("expected clicking emergency stop pill to invoke EmergencyStop callback")
	}

	// Open Settings and verify background-first automation controls render and persist.
	model.OpenSettings()
	tt.Frame()
	if !tt.HasText(locales.SettingsChromeEnable()) {
		t.Fatalf("expected Chrome Use switch in Settings")
	}
	flip(t, tt, locales.SettingsChromeEnable())
	got := store.Get()
	if !got.BrowserUse.Enabled {
		t.Fatalf("expected BrowserUse.Enabled saved as true")
	}
	if !got.BrowserUse.Headless {
		t.Fatalf("expected BrowserUse.Headless to remain true by default (background mode)")
	}
	if got.ComputerUse.AllowForegroundTakeover {
		t.Fatalf("expected ComputerUse.AllowForegroundTakeover to remain false by default")
	}

	// Verify the live Chrome preview PiP card renders when receiving a frame.
	model.CloseSettings()
	img := image.NewRGBA(image.Rect(0, 0, 64, 40))
	img.Set(0, 0, color.RGBA{G: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	model.UpdateChromePreview(ChromeLiveFrame{
		Active: true,
		Host:   "klogs-insight.chowbus.com",
		Action: "点击 e1",
		PNG:    buf.Bytes(),
	})
	tt.Frame()
	if !tt.HasText("klogs-insight.chowbus.com") {
		t.Fatalf("expected live browser preview PiP card header to show current host")
	}
}
