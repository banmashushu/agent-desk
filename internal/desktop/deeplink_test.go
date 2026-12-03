package desktop

import "testing"

func TestParseNewSessionLink(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		wantOK     bool
		wantPath   string
		wantPrompt string
	}{
		{
			name:   "bare new",
			raw:    "agentdesk://new",
			wantOK: true,
		},
		{
			name:   "new with trailing slash",
			raw:    "agentdesk://new/",
			wantOK: true,
		},
		{
			name:       "path and prompt",
			raw:        "agentdesk://new?path=%2FUsers%2Fdev%2Fapp&prompt=Fix+PROJ-42",
			wantOK:     true,
			wantPath:   "/Users/dev/app",
			wantPrompt: "Fix PROJ-42",
		},
		{
			name:       "utf8 multiline prompt and spaces in path",
			raw:        "agentdesk://new?path=%2FUsers%2Fdev%2Fmy%20repo&prompt=%E6%9F%A5%E7%9C%8B+Slack+%E8%AE%A8%E8%AE%BA%0A%E8%AF%B7%E5%AE%9A%E4%BD%8D%E5%8E%9F%E5%9B%A0",
			wantOK:     true,
			wantPath:   "/Users/dev/my repo",
			wantPrompt: "查看 Slack 讨论\n请定位原因",
		},
		{
			name:       "prompt only",
			raw:        "agentdesk://new?prompt=hello",
			wantOK:     true,
			wantPrompt: "hello",
		},
		{
			name:     "path only",
			raw:      "agentdesk://new?path=/tmp/repo",
			wantOK:   true,
			wantPath: "/tmp/repo",
		},
		{
			name:       "case insensitive scheme and host",
			raw:        "AgentDesk://NEW?prompt=ok",
			wantOK:     true,
			wantPrompt: "ok",
		},
		{
			name:   "extra path segment ignored",
			raw:    "agentdesk://new/extra?prompt=nope",
			wantOK: false,
		},
		{
			name:   "other host ignored",
			raw:    "agentdesk://settings",
			wantOK: false,
		},
		{
			name:   "empty host ignored",
			raw:    "agentdesk://?prompt=nope",
			wantOK: false,
		},
		{
			name:   "different scheme ignored",
			raw:    "https://new?prompt=nope",
			wantOK: false,
		},
		{
			name:   "empty string ignored",
			raw:    "",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseNewSessionLink(tc.raw)
			if ok != tc.wantOK {
				t.Fatalf("parseNewSessionLink(%q) ok = %v, want %v (got=%+v)", tc.raw, ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.Path != tc.wantPath || got.Prompt != tc.wantPrompt {
				t.Fatalf("parseNewSessionLink(%q) = %+v, want {Path:%q Prompt:%q}", tc.raw, got, tc.wantPath, tc.wantPrompt)
			}
		})
	}
}

func TestHasDeepLinkArg(t *testing.T) {
	if !hasDeepLinkArg([]string{"agent-desk", "agentdesk://new?prompt=hi"}) {
		t.Fatal("expected true for agentdesk:// argument")
	}
	if !hasDeepLinkArg([]string{"agent-desk", "AGENTDESK://unknown"}) {
		t.Fatal("expected true for uppercase AGENTDESK:// argument")
	}
	if hasDeepLinkArg([]string{"agent-desk", "--flag", "/tmp/file"}) {
		t.Fatal("expected false when no agentdesk:// argument is present")
	}
}
