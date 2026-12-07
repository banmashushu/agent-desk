package view

import (
	"context"
	"path/filepath"
	"slices"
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
	m.settings.remoteChannelSecret = "im-signing-secret-42"
	m.settings.remoteAllowedSenders = "ou_feishu_1, U012345\nou_feishu_1 ; ding_boss"

	tt := ui.NewTester(m.Root, 1280, 4400)
	tt.Frame()

	if _, ok := tt.Find(locales.SettingsRemoteTitle()); !ok {
		t.Fatal("expected Remote Approval section in Settings")
	}
	if _, ok := tt.Find(locales.SettingsRemoteChannelsLocked()); !ok {
		t.Fatal("expected Locked IM channels badge before saving secret & allowlist")
	}
	if err := tt.Click(locales.SettingsRemoteSave()); err != nil {
		t.Fatalf("click Save Remote Settings: %v", err)
	}
	tt.Frame()
	if appliedCfg.WebhookURL != "https://open.feishu.cn/open-apis/bot/v2/hook/test" {
		t.Fatalf("applied WebhookURL = %q", appliedCfg.WebhookURL)
	}
	if appliedCfg.ChannelSecret != "im-signing-secret-42" {
		t.Fatalf("applied ChannelSecret = %q", appliedCfg.ChannelSecret)
	}
	wantSenders := []string{"ou_feishu_1", "U012345", "ding_boss"}
	if !slices.Equal(appliedCfg.AllowedSenders, wantSenders) {
		t.Fatalf("applied AllowedSenders = %v, want %v", appliedCfg.AllowedSenders, wantSenders)
	}
	if _, ok := tt.Find(locales.SettingsRemoteChannelsReady()); !ok {
		t.Fatal("expected Ready IM channels badge after saving secret & allowlist")
	}
	if err := tt.Click(locales.SettingsRemoteTestWebhook()); err != nil {
		t.Fatalf("click Test Webhook: %v", err)
	}
	tt.Frame()
	if webhookTested != "https://open.feishu.cn/open-apis/bot/v2/hook/test" {
		t.Fatalf("webhookTested = %q", webhookTested)
	}

	// Enable the remote bridge and verify the offline QR code card renders,
	// caches the encoded matrix, and exposes copyable platform callback URLs.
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
	for _, tc := range []struct {
		platform string
		wantURL  string
	}{
		{"Feishu", "http://127.0.0.1:19333/api/channels/feishu"},
		{"DingTalk", "http://127.0.0.1:19333/api/channels/dingtalk"},
		{"Slack", "http://127.0.0.1:19333/api/channels/slack"},
	} {
		if err := tt.Click(locales.SettingsRemoteCopyEndpoint(tc.platform)); err != nil {
			t.Fatalf("copy %s callback URL: %v", tc.platform, err)
		}
		if got := tt.Clipboard(); got != tc.wantURL {
			t.Fatalf("%s clipboard URL = %q, want %q", tc.platform, got, tc.wantURL)
		}
	}
}
