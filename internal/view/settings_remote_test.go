package view

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestSettingsRemoteBridgeControls(t *testing.T) {
	store, err := config.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var appliedCfg config.RemoteSettings
	var webhookTested string
	core := newFakeCore()
	m := NewModel(core)
	m.background = func(f func()) { f() }
	m.post = func(f func()) { f() }
	m.UseSettings(Settings{
		Store:  store,
		Locale: func() string { return "en" },
		Remote: RemoteHooks{
			Apply: func(cfg config.RemoteSettings) error {
				appliedCfg = cfg
				return nil
			},
			Status: func() (bool, string) {
				if appliedCfg.Enabled {
					return true, "http://127.0.0.1:19333/?token=" + appliedCfg.Token
				}
				return false, ""
			},
			TestWebhook: func(_ context.Context, url string) error {
				webhookTested = url
				return nil
			},
		},
	})
	m.OpenSettings()
	m.settings.remoteWebhookURL = "https://open.feishu.cn/open-apis/bot/v2/hook/test"

	tt := ui.NewTester(m.Root, 1280, 3800)
	tt.Frame()

	if _, ok := tt.Find(locales.SettingsRemoteTitle()); !ok {
		t.Fatal("expected Remote Approval section in Settings")
	}
	if err := tt.Click(locales.SettingsRemoteSave()); err != nil {
		t.Fatalf("click Save Remote Settings: %v", err)
	}
	tt.Frame()
	if appliedCfg.WebhookURL != "https://open.feishu.cn/open-apis/bot/v2/hook/test" {
		t.Fatalf("applied WebhookURL = %q", appliedCfg.WebhookURL)
	}
	if err := tt.Click(locales.SettingsRemoteTestWebhook()); err != nil {
		t.Fatalf("click Test Webhook: %v", err)
	}
	tt.Frame()
	if webhookTested != "https://open.feishu.cn/open-apis/bot/v2/hook/test" {
		t.Fatalf("webhookTested = %q", webhookTested)
	}

	// Enable the remote bridge and verify the offline QR code card renders
	// and caches the encoded matrix.
	next := store.Get()
	next.Remote.Enabled = true
	m.applyRemoteSettings(next)
	tt.Frame()
	if _, ok := tt.Find(locales.SettingsRemoteQRTitle()); !ok {
		t.Fatal("expected QR code card when remote bridge is running")
	}
	if m.settings.remoteQRCode == nil || m.settings.remoteQRCode.Size <= 0 {
		t.Fatalf("expected cached QR code matrix, got %v", m.settings.remoteQRCode)
	}
}
