package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestConsecutiveToolCallsGroupAndExpand(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Steps = []agent.Step{{Title: "Verify", Status: agent.StepInProgress}}
	sessions[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "check the repo"},
		{ID: "t1", Kind: agent.ItemTool, Title: "git status", Text: "clean"},
		{ID: "t-meta", Kind: agent.ItemTool, Title: "TodoWrite", Text: "ok"}, // hidden meta tool must not split burst
		{ID: "t2", Kind: agent.ItemTool, Title: "npm run dev", Text: "Local: http://localhost:5173/"},
		{ID: "t3", Kind: agent.ItemTool, Title: "go test ./...", Text: "FAIL pkg", Failed: true},
		{ID: "a1", Kind: agent.ItemAgent, Text: "Found one failing test."},
		{ID: "t4", Kind: agent.ItemTool, Title: "go vet ./...", Text: "ok"}, // standalone single tool
	}
	core.replace(sessions)

	entries := buildTranscriptEntries(sessions[0])
	if len(entries) != 4 {
		t.Fatalf("expected 4 entries (user, 3-tool group, agent, single tool), got %d", len(entries))
	}
	if len(entries[1].tools) != 3 || entries[1].key != "tg:t1" {
		t.Fatalf("expected 3-tool group keyed tg:t1, got %+v", entries[1])
	}
	if len(entries[3].tools) != 0 || entries[3].item.ID != "t4" {
		t.Fatalf("expected standalone single tool t4, got %+v", entries[3])
	}

	m := NewModel(core)
	tt := newTester(t, m)
	summary := locales.ToolGroupSummary("3")
	if !tt.HasText(summary) {
		t.Fatalf("expected group summary %q; texts = %q", summary, tt.Texts())
	}
	if !tt.HasText(locales.ToolGroupFailed("1")) {
		t.Fatalf("expected failed count badge; texts = %q", tt.Texts())
	}
	if !tt.HasText("http://localhost:5173/") {
		t.Fatalf("expected detected URL surfaced on collapsed group header")
	}
	// Individual tool titles (other than latest preview) stay hidden until expanded.
	if tt.HasText("git status") {
		t.Fatalf("expected individual grouped tool hidden while collapsed")
	}

	// Click summary row to expand all 3 tools.
	if err := tt.Click(summary); err != nil {
		t.Fatalf("click group summary: %v", err)
	}
	tt.Frame()
	if !tt.HasText("git status") || !tt.HasText("npm run dev") {
		t.Fatalf("expected expanded group to show individual tools; texts = %q", tt.Texts())
	}
}

func TestInterleavedThinkingAndToolsGroupIntoOneCard(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "audit repo"},
		{ID: "t1", Kind: agent.ItemTool, Title: "ls -1", Text: "a.go"},
		{ID: "t2", Kind: agent.ItemTool, Title: "git diff", Text: "ok"},
		{ID: "th1", Kind: agent.ItemThinking, Text: "**Preparing isolated workspace**\nDetails 1"},
		{ID: "th2", Kind: agent.ItemThinking, Text: "**Checking changes**\nDetails 2"},
		{ID: "t3", Kind: agent.ItemTool, Title: "rg -n func", Text: "hit"},
		{ID: "a1", Kind: agent.ItemAgent, Text: "All done."},
	}
	core.replace(sessions)

	entries := buildTranscriptEntries(sessions[0])
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries (user, 1 unified activity group, agent), got %d", len(entries))
	}
	if len(entries[1].tools) != 5 {
		t.Fatalf("expected 5 grouped items (2 thinking + 3 tools), got %d", len(entries[1].tools))
	}

	m := NewModel(core)
	tt := newTester(t, m)
	summary := locales.ActivityGroupMixed("2", "3")
	if !tt.HasText(summary) {
		t.Fatalf("expected unified thinking+tools summary %q; texts = %q", summary, tt.Texts())
	}
	if tt.HasText("ls -1") {
		t.Fatalf("expected grouped tool rows hidden until expanded")
	}
	if err := tt.Click(summary); err != nil {
		t.Fatalf("expand unified card: %v", err)
	}
	tt.Frame()
	if !tt.HasText("ls -1") || !tt.HasText("Preparing isolated workspace") {
		t.Fatalf("expected expanded unified card to reveal both tools and cleaned thinking; texts = %q", tt.Texts())
	}
	if tt.HasText("**Preparing isolated workspace**") {
		t.Fatalf("expected raw markdown asterisks stripped from thinking summary; texts = %q", tt.Texts())
	}
}

func TestLinkifyFileRefsAndHandleMarkdownLink(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "internal", "view")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	goFile := filepath.Join(sub, "sidebar.go")
	if err := os.WriteFile(goFile, []byte("package view\n// line 2\n// line 3\n// line 4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	htmlFile := filepath.Join(dir, "demo.html")
	if err := os.WriteFile(htmlFile, []byte("<h1>Demo</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	md := strings.Join([]string{
		"Look at `internal/view/sidebar.go:3` and bare internal/view/sidebar.go:4.",
		"Missing `does/not/exist.go:9` stays plain.",
		"```go",
		"// internal/view/sidebar.go:2 inside fence stays untouched",
		"```",
	}, "\n")
	linked := linkifyFileRefs(dir, md)

	if !strings.Contains(linked, "[`internal/view/sidebar.go:3`](agentdesk-file://internal/view/sidebar.go#L3)") {
		t.Fatalf("inline code file:line not linkified:\n%s", linked)
	}
	if !strings.Contains(linked, "[internal/view/sidebar.go:4](agentdesk-file://internal/view/sidebar.go#L4)") {
		t.Fatalf("bare file:line not linkified:\n%s", linked)
	}
	if strings.Contains(linked, "agentdesk-file://does/not/exist.go") {
		t.Fatalf("nonexistent file should not be linkified:\n%s", linked)
	}
	if strings.Contains(linked, "sidebar.go#L2") {
		t.Fatalf("fenced code block should not be linkified:\n%s", linked)
	}

	// Test click routing: normal click -> Code Preview at line; Cmd+Click -> IDE at line.
	c := &fakeCore{sessions: []agent.Snapshot{{ID: "s1", Provider: agent.Claude, Cwd: dir}}}
	m := NewModel(c)
	var idePath string
	var ideLine int
	m.openEditorAt = func(_ string, target string, line int) error {
		idePath = target
		ideLine = line
		return nil
	}
	fake := &fakeWebPreviewBrowser{}
	m.SetWebPreviewFactory(func() (WebPreviewBrowser, error) { return fake, nil })
	var extURL string
	m.openExternal = func(u string) error {
		extURL = u
		return nil
	}

	// Normal click on code file -> built-in code preview at line 3.
	m.HandleMarkdownLink(c.sessions[0], "agentdesk-file://internal/view/sidebar.go#L3", false)
	if !m.codePreview.open || m.codePreview.relPath != "internal/view/sidebar.go" {
		t.Fatalf("expected code preview opened for sidebar.go, got open=%v rel=%q", m.codePreview.open, m.codePreview.relPath)
	}

	// Cmd+Click on code file -> external IDE at exact line 4.
	m.HandleMarkdownLink(c.sessions[0], "agentdesk-file://internal/view/sidebar.go#L4", true)
	if idePath != goFile || ideLine != 4 {
		t.Fatalf("expected IDE opened at %s:4, got %s:%d", goFile, idePath, ideLine)
	}

	// Normal click on HTML file without line -> embedded Web Preview; Cmd+Click -> external browser.
	m.HandleMarkdownLink(c.sessions[0], "demo.html", false)
	if !m.webPreview.active || len(fake.navigated) == 0 || !strings.HasSuffix(fake.navigated[0], "/demo.html") {
		t.Fatalf("expected HTML link to open embedded preview, active=%v nav=%+v", m.webPreview.active, fake.navigated)
	}
	m.HandleMarkdownLink(c.sessions[0], "demo.html", true)
	if !strings.HasSuffix(extURL, "/demo.html") {
		t.Fatalf("expected Cmd+Click on HTML to open external browser, got %q", extURL)
	}

	// CloseWebPreview blanks webview to free memory and reopens cleanly on next open.
	m.CloseWebPreview()
	if len(fake.navigated) < 2 || fake.navigated[len(fake.navigated)-1] != "about:blank" {
		t.Fatalf("expected CloseWebPreview to blank webview, got %+v", fake.navigated)
	}
	m.OpenWebPreview()
	if fake.navigated[len(fake.navigated)-1] == "about:blank" {
		t.Fatalf("expected reopening web preview to reload URL, got %+v", fake.navigated)
	}
}
