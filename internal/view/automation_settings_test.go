package view

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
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
	if !tt.HasText(locales.SettingsClaudeChrome()) {
		t.Fatalf("expected Claude in Chrome switch in Settings")
	}
	// Searching "claude" in Settings surfaces the Automation section's Claude in Chrome switch.
	model.settings.searchQuery = "claude"
	tt.Frame()
	if !tt.HasText(locales.SettingsClaudeChrome()) {
		t.Fatalf("expected searching \"claude\" in Settings to show Claude in Chrome switch")
	}
	model.settings.searchQuery = ""
	tt.Frame()
	if !store.Get().ClaudeChrome {
		t.Fatalf("expected ClaudeChrome to default to true")
	}
	flip(t, tt, locales.SettingsClaudeChrome())
	if store.Get().ClaudeChrome {
		t.Fatalf("expected ClaudeChrome saved as false after toggling off")
	}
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

func TestChromeLivePreviewScopedToSessionAndDraggable(t *testing.T) {
	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{ID: "sess-a", Title: "Session A", Provider: agent.Claude, Status: agent.StatusWorking},
		{ID: "sess-b", Title: "Session B", Provider: agent.Codex, Status: agent.StatusDone},
	}
	model := NewModel(core)
	model.Select("sess-a")

	img := image.NewRGBA(image.Rect(0, 0, 64, 40))
	img.Set(0, 0, color.RGBA{G: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	model.UpdateChromePreview(ChromeLiveFrame{
		Active:    true,
		SessionID: "sess-a",
		Host:      "127.0.0.1:8766",
		Action:    "点击 e3",
		PNG:       buf.Bytes(),
	})

	tt := ui.NewTester(model.Root, 1280, 800)
	tt.Frame()
	if !tt.HasText("127.0.0.1:8766") {
		t.Fatalf("expected Chrome preview to appear on owning session sess-a")
	}

	// Switching to another session must hide sess-a's preview.
	model.Select("sess-b")
	tt.Frame()
	if tt.HasText("127.0.0.1:8766") {
		t.Fatalf("Chrome preview for sess-a leaked onto unrelated session sess-b")
	}

	// Switching back to sess-a restores the preview.
	model.Select("sess-a")
	tt.Frame()
	if !tt.HasText("127.0.0.1:8766") {
		t.Fatalf("expected Chrome preview to reappear when returning to sess-a")
	}

	// Dragging the header moves the PiP card and persists its clamped position.
	before, ok := tt.Find("127.0.0.1:8766")
	if !ok {
		t.Fatal("could not locate preview header node for drag")
	}
	startX := before.X + before.W/2
	startY := before.Y + before.H/2
	tt.Press(startX, startY)
	tt.Move(startX-110, startY+70)
	tt.Move(startX-220, startY+140)
	tt.Release(startX-220, startY+140)
	tt.Frame()
	if !model.chromePreview.hasPos {
		t.Fatal("expected dragging preview header to record custom PiP position")
	}
	after, ok := tt.Find("127.0.0.1:8766")
	if !ok {
		t.Fatal("preview header disappeared after drag")
	}
	if after.X >= before.X-100 || after.Y <= before.Y+60 {
		t.Fatalf("preview did not move as expected: before=(%.1f,%.1f) after=(%.1f,%.1f)", before.X, before.Y, after.X, after.Y)
	}

	// When the owning session finishes its turn, the floating preview hides automatically.
	core.sessions[0].Status = agent.StatusDone
	model.Refresh()
	tt.Frame()
	if tt.HasText("127.0.0.1:8766") {
		t.Fatal("expected Chrome preview to disappear once owning session finishes")
	}

	// Receiving Released=true removes the stored preview entry cleanly.
	core.sessions[0].Status = agent.StatusWorking
	model.Refresh()
	model.UpdateChromePreview(ChromeLiveFrame{Active: false, Released: true, SessionID: "sess-a"})
	tt.Frame()
	if tt.HasText("127.0.0.1:8766") {
		t.Fatal("expected Released=true to dismiss Chrome preview")
	}
}
