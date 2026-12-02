package agent

import "strings"

// envPrefixes are the environment variables only one agent's CLI reads, by
// prefix: the service, account and settings it runs with.
var envPrefixes = map[Provider][]string{
	Claude:      {"ANTHROPIC_", "CLAUDE_"},
	Codex:       {"OPENAI_", "CODEX_"},
	Antigravity: {"GEMINI_", "ANTIGRAVITY_"},
}

// OwnsEnv reports whether key is a setting only agent p reads, such as
// ANTHROPIC_BASE_URL for Claude.
func OwnsEnv(p Provider, key string) bool {
	for _, prefix := range envPrefixes[p] {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}
