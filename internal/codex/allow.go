package codex

// allowedMethods are the only methods agent-desk ever sends to the Codex app
// server. Signing in, out or switching accounts is not among them: the app
// server must keep using the user's own `codex login`, which is what keeps
// agent-desk clear of workspace rules against third-party sign-ins.
var allowedMethods = map[string]bool{
	"initialize":                           true,
	"initialized":                          true,
	"account/read":                         true,
	"account/rateLimits/read":              true,
	"account/rateLimitResetCredit/consume": true,
	"model/list":                           true,
	// Read-only: the configured default model and effort, installed skills, and connectors.
	"config/read":          true,
	"skills/list":          true,
	"app/list":             true,
	"thread/start":         true,
	"thread/resume":        true,
	"thread/fork":          true,
	"thread/read":          true,
	"thread/list":          true,
	"thread/loaded/list":   true,
	"thread/turns/list":    true,
	"thread/items/list":    true,
	"thread/compact/start": true,
	"turn/start":           true,
	"turn/steer":         true,
	"turn/interrupt":     true,
}

func allowed(method string) bool { return allowedMethods[method] }
