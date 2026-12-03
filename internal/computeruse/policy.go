package computeruse

import (
	"fmt"
	"strings"

	"agent-desk/internal/config"
)

// CheckBundleID verifies that bundleID is permitted by ComputerUseSettings.
// Built-in and user-configured denylists always win over allowlists.
func CheckBundleID(bundleID string, cfg config.ComputerUseSettings) error {
	norm := strings.ToLower(strings.TrimSpace(bundleID))
	if norm == "" {
		return fmt.Errorf("computeruse: bundle_id is required")
	}
	for _, rule := range cfg.EffectiveDeniedBundleIDs() {
		if matchBundleRule(rule, norm) {
			return fmt.Errorf("computeruse: app %q is blocked by security denylist (%s)", bundleID, rule)
		}
	}
	allowed := cfg.AllowedBundleIDList()
	if len(allowed) > 0 {
		for _, rule := range allowed {
			if matchBundleRule(rule, norm) {
				return nil
			}
		}
		return fmt.Errorf("computeruse: app %q is not in allowedBundleIDs", bundleID)
	}
	return nil
}

func matchBundleRule(rule, bundleID string) bool {
	r := strings.ToLower(strings.TrimSpace(rule))
	if r == "" {
		return false
	}
	if r == "*" {
		return true
	}
	if strings.HasSuffix(r, ".*") {
		prefix := strings.TrimSuffix(r, "*")
		return strings.HasPrefix(bundleID, prefix)
	}
	return bundleID == r
}
