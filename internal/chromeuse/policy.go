package chromeuse

import (
	"fmt"
	"net/url"
	"strings"

	"agent-desk/internal/config"
)

// CheckURL validates rawURL against Chrome Use scheme and origin rules.
func CheckURL(rawURL string, cfg config.BrowserUseSettings) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return fmt.Errorf("chromeuse: empty URL")
	}
	if rawURL == "about:blank" {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("chromeuse: invalid URL %q: %w", rawURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("chromeuse: scheme %q is blocked by browser policy (only http/https allowed)", scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return fmt.Errorf("chromeuse: URL %q has no host", rawURL)
	}
	origin := strings.ToLower(u.Scheme + "://" + u.Host)

	for _, rule := range cfg.DeniedOriginList() {
		if matchOriginRule(rule, origin, host) {
			return fmt.Errorf("chromeuse: origin %q is blocked by deniedOrigins rule %q", origin, rule)
		}
	}
	allowed := cfg.AllowedOriginList()
	if len(allowed) > 0 {
		for _, rule := range allowed {
			if matchOriginRule(rule, origin, host) {
				return nil
			}
		}
		return fmt.Errorf("chromeuse: origin %q is not in allowedOrigins", origin)
	}
	return nil
}

func matchOriginRule(rule, origin, host string) bool {
	r := strings.ToLower(strings.TrimSpace(rule))
	if r == "" {
		return false
	}
	if r == "*" {
		return true
	}
	if strings.Contains(r, "://") {
		r = strings.TrimRight(r, "/")
		return origin == r
	}
	if strings.HasPrefix(r, "*.") {
		suffix := r[1:] // ".example.com"
		return host == r[2:] || strings.HasSuffix(host, suffix)
	}
	return host == r
}
