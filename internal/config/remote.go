package config

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
)

const DefaultRemotePort = 19333

// RemoteSettings configures the opt-in local/LAN Remote Approval & Mobile
// Control Bridge and optional Slack/Feishu/DingTalk/Discord webhook alerts.
type RemoteSettings struct {
	Enabled        bool     `json:"enabled"`
	Port           int      `json:"port,omitempty"`
	BindLAN        bool     `json:"bindLan,omitempty"`
	Token          string   `json:"token,omitempty"`
	WebhookURL     string   `json:"webhookUrl,omitempty"`
	NotifyAsk      bool     `json:"notifyAsk,omitempty"`
	NotifyDone     bool     `json:"notifyDone,omitempty"`
	ChannelSecret  string   `json:"channelSecret,omitempty"`
	AllowedSenders []string `json:"allowedSenders,omitempty"`
}

// DefaultRemoteSettings returns safe opt-in defaults (disabled, loopback-only).
func DefaultRemoteSettings() RemoteSettings {
	return RemoteSettings{
		Enabled:   false,
		Port:      DefaultRemotePort,
		BindLAN:   false,
		NotifyAsk: true,
	}
}

// EffectivePort returns the configured port or DefaultRemotePort.
func (r RemoteSettings) EffectivePort() int {
	if r.Port >= 1024 && r.Port <= 65535 {
		return r.Port
	}
	return DefaultRemotePort
}

// BindHost returns "0.0.0.0" when LAN access is explicitly opted in, or "127.0.0.1".
func (r RemoteSettings) BindHost() string {
	if r.BindLAN {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

// EnsureToken generates a cryptographically random 32-hex-character bearer token
// if Token is empty and returns it.
func (r *RemoteSettings) EnsureToken() string {
	if strings.TrimSpace(r.Token) != "" {
		return strings.TrimSpace(r.Token)
	}
	r.Token = GenerateRemoteToken()
	return r.Token
}

// GenerateRemoteToken returns a fresh 128-bit hex token.
func GenerateRemoteToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
