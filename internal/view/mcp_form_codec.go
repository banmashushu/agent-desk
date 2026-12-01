package view

import (
	"maps"
	"slices"
	"strconv"
	"strings"
)

// The MCP form shows args one per line and env one KEY=VALUE per line, so
// both round-trip exactly: a value that is empty, spans lines, starts with
// a quote or has spaces at its ends is written as a Go-quoted string
// ("a\nb"), and read back unquoted. Anything else is shown as it is.

func mcpNeedsQuote(v string) bool {
	return v == "" || strings.ContainsAny(v, "\n\r") || strings.HasPrefix(v, `"`) ||
		strings.TrimSpace(v) != v
}

func mcpQuote(v string) string {
	if mcpNeedsQuote(v) {
		return strconv.Quote(v)
	}
	return v
}

// mcpUnquote reads one trimmed field: a quoted string unquoted, else as is.
func mcpUnquote(v string) string {
	if strings.HasPrefix(v, `"`) {
		if u, err := strconv.Unquote(v); err == nil {
			return u
		}
	}
	return v
}

// formatMCPArgs writes args one per line.
func formatMCPArgs(args []string) string {
	lines := make([]string, len(args))
	for i, a := range args {
		lines[i] = mcpQuote(a)
	}
	return strings.Join(lines, "\n")
}

// parseMCPArgs reads one arg per line; blank lines are skipped, and an
// empty arg is written "".
func parseMCPArgs(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, mcpUnquote(line))
	}
	return out
}

// formatMCPEnv writes env one KEY=VALUE per line, keys sorted.
func formatMCPEnv(env map[string]string) string {
	lines := make([]string, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		lines = append(lines, k+"="+mcpQuote(env[k]))
	}
	return strings.Join(lines, "\n")
}

// parseMCPEnv reads KEY=VALUE lines. A line with nothing after "=" is a
// hint left blank and is not set; an empty value is written KEY="".
func parseMCPEnv(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			continue
		}
		out[k] = mcpUnquote(v)
	}
	return out
}
