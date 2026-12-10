package chromeuse

import (
	"fmt"
	"net"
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
	host, origin := normalizeOriginHost(scheme, u.Hostname(), u.Port())
	if host == "" {
		return fmt.Errorf("chromeuse: URL %q has no host", rawURL)
	}

	for _, rule := range cfg.DeniedOriginList() {
		if matchOriginRule(rule, scheme, origin, host) {
			return fmt.Errorf("chromeuse: origin %q is blocked by deniedOrigins rule %q", origin, rule)
		}
	}
	allowed := cfg.AllowedOriginList()
	if len(allowed) > 0 {
		for _, rule := range allowed {
			if matchOriginRule(rule, scheme, origin, host) {
				return nil
			}
		}
		return fmt.Errorf("chromeuse: origin %q is not in allowedOrigins", origin)
	}
	return nil
}

// normalizeOriginHost strips trailing DNS dots and default ports (:80 for http,
// :443 for https) so equivalent host/origin representations cannot bypass
// allowlist/denylist rules.
func normalizeOriginHost(scheme, rawHost, rawPort string) (normHost, normOrigin string) {
	normHost = strings.TrimRight(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if normHost == "" {
		return "", ""
	}
	port := strings.TrimSpace(rawPort)
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	hostPort := normHost
	if port != "" {
		hostPort = net.JoinHostPort(normHost, port)
	} else if strings.Contains(normHost, ":") {
		hostPort = "[" + normHost + "]"
	}
	return normHost, scheme + "://" + hostPort
}

func matchOriginRule(rule, scheme, origin, host string) bool {
	r := strings.ToLower(strings.TrimSpace(rule))
	if r == "" {
		return false
	}
	if r == "*" {
		return true
	}
	if strings.Contains(r, "://") {
		r = strings.TrimRight(r, "/")
		if strings.HasSuffix(r, ":*") {
			base := strings.TrimSuffix(r, ":*")
			if ru, err := url.Parse(base); err == nil {
				rScheme := strings.ToLower(ru.Scheme)
				rHost, _ := normalizeOriginHost(rScheme, ru.Hostname(), "")
				return rScheme == scheme && rHost != "" && rHost == host
			}
		}
		if ru, err := url.Parse(r); err == nil {
			rScheme := strings.ToLower(ru.Scheme)
			_, rOrigin := normalizeOriginHost(rScheme, ru.Hostname(), ru.Port())
			if rOrigin != "" {
				return origin == rOrigin
			}
		}
		return origin == r
	}
	r = strings.TrimRight(r, ".")
	if r == "" {
		return false
	}
	if strings.HasPrefix(r, "*.") {
		base := strings.TrimPrefix(r, "*.")
		if base == "" {
			return false
		}
		return host == base || strings.HasSuffix(host, "."+base)
	}
	return host == r
}
