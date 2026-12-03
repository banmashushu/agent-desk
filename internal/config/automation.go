package config

import "strings"

const (
	// DefaultChromeCDPPort is the loopback port Chrome listens on for CDP.
	DefaultChromeCDPPort = 9222
)

// DefaultDeniedBundleIDs protects macOS password managers, keychains and
// security dialogs from automated desktop input by default.
var DefaultDeniedBundleIDs = []string{
	"com.apple.keychainaccess",
	"com.apple.SecurityAgent",
	"com.apple.systempreferences",
	"com.1password.1password",
	"com.agilebits.onepassword7",
	"com.bitwarden.desktop",
	"org.keepassxc.keepassxc",
}

// BrowserUseSettings governs cross-engine Chrome Use over CDP.
// List fields are comma- or newline-separated strings so Settings remains a
// comparable value type with no slice aliasing.
type BrowserUseSettings struct {
	Enabled        bool   `json:"enabled,omitempty"`
	CDPPort        int    `json:"cdpPort,omitempty"`
	AutoLaunch     bool   `json:"autoLaunch"`
	Headless       bool   `json:"headless"`
	AllowEvalJS    bool   `json:"allowEvalJS,omitempty"`
	AllowedOrigins string `json:"allowedOrigins,omitempty"`
	DeniedOrigins  string `json:"deniedOrigins,omitempty"`
}

// ComputerUseSettings governs background-first macOS desktop automation.
type ComputerUseSettings struct {
	Enabled                 bool   `json:"enabled,omitempty"`
	AllowForegroundTakeover bool   `json:"allowForegroundTakeover,omitempty"`
	AllowedBundleIDs        string `json:"allowedBundleIDs,omitempty"`
	DeniedBundleIDs         string `json:"deniedBundleIDs,omitempty"`
}

// DefaultBrowserUse returns safe, background-first Chrome Use defaults.
func DefaultBrowserUse() BrowserUseSettings {
	return BrowserUseSettings{
		Enabled:    false,
		CDPPort:    DefaultChromeCDPPort,
		AutoLaunch: true,
		Headless:   true,
	}
}

// DefaultComputerUse returns safe, zero-focus-steal Computer Use defaults.
func DefaultComputerUse() ComputerUseSettings {
	return ComputerUseSettings{
		Enabled:                 false,
		AllowForegroundTakeover: false,
	}
}

// EffectiveCDPPort returns the configured port or DefaultChromeCDPPort.
func (b BrowserUseSettings) EffectiveCDPPort() int {
	if b.CDPPort < 1024 || b.CDPPort > 65535 {
		return DefaultChromeCDPPort
	}
	return b.CDPPort
}

// AllowedOriginList parses AllowedOrigins into trimmed non-empty rules.
func (b BrowserUseSettings) AllowedOriginList() []string { return splitRuleList(b.AllowedOrigins) }

// DeniedOriginList parses DeniedOrigins into trimmed non-empty rules.
func (b BrowserUseSettings) DeniedOriginList() []string { return splitRuleList(b.DeniedOrigins) }

// AllowedBundleIDList parses AllowedBundleIDs into trimmed lowercase IDs.
func (c ComputerUseSettings) AllowedBundleIDList() []string {
	raw := splitRuleList(c.AllowedBundleIDs)
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		out = append(out, strings.ToLower(s))
	}
	return out
}

// EffectiveDeniedBundleIDs merges built-in protected macOS apps with any user entries.
func (c ComputerUseSettings) EffectiveDeniedBundleIDs() []string {
	seen := make(map[string]struct{}, len(DefaultDeniedBundleIDs)+4)
	out := make([]string, 0, len(DefaultDeniedBundleIDs)+4)
	add := func(id string) {
		norm := strings.ToLower(strings.TrimSpace(id))
		if norm == "" {
			return
		}
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	for _, id := range DefaultDeniedBundleIDs {
		add(id)
	}
	for _, id := range splitRuleList(c.DeniedBundleIDs) {
		add(id)
	}
	return out
}

func splitRuleList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if s := strings.TrimSpace(f); s != "" {
			out = append(out, s)
		}
	}
	return out
}
