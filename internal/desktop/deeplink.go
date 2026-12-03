package desktop

import (
	"net/url"
	"strings"
)

const deepLinkScheme = "agentdesk"

// newSessionLink holds the parsed parameters of an agentdesk://new deep link.
type newSessionLink struct {
	Path   string
	Prompt string
}

// parseNewSessionLink parses an external agentdesk://new?path=...&prompt=...
// deep link. Any other scheme, host, or path is ignored (returns ok=false).
func parseNewSessionLink(rawURL string) (newSessionLink, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return newSessionLink{}, false
	}
	if !strings.EqualFold(u.Scheme, deepLinkScheme) {
		return newSessionLink{}, false
	}
	if !strings.EqualFold(u.Host, "new") {
		return newSessionLink{}, false
	}
	if u.Path != "" && u.Path != "/" {
		return newSessionLink{}, false
	}
	q := u.Query()
	return newSessionLink{
		Path:   q.Get("path"),
		Prompt: q.Get("prompt"),
	}, true
}

// workflowLink holds the parsed parameters of an agentdesk://workflow/<id> deep link.
type workflowLink struct {
	ID   string
	Path string
	Task string
}

// parseWorkflowLink parses agentdesk://workflow/<id>?path=<dir>&task=<prompt>.
func parseWorkflowLink(rawURL string) (workflowLink, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return workflowLink{}, false
	}
	if !strings.EqualFold(u.Scheme, deepLinkScheme) || !strings.EqualFold(u.Host, "workflow") {
		return workflowLink{}, false
	}
	id := strings.Trim(strings.TrimSpace(u.Path), "/")
	if id == "" || strings.Contains(id, "/") {
		return workflowLink{}, false
	}
	q := u.Query()
	return workflowLink{
		ID:   id,
		Path: q.Get("path"),
		Task: q.Get("task"),
	}, true
}

// hasDeepLinkArg reports whether any CLI argument passed to a second instance
// is an agentdesk:// URL (which MyGo forwards separately to OnOpenURL).
func hasDeepLinkArg(args []string) bool {
	prefix := deepLinkScheme + ":"
	for _, a := range args {
		trimmed := strings.TrimSpace(a)
		if len(trimmed) >= len(prefix) && strings.EqualFold(trimmed[:len(prefix)], prefix) {
			return true
		}
	}
	return false
}
