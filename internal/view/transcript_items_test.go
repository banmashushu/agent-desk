package view

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func TestToolPreview(t *testing.T) {
	if p, n, cut := toolPreview("ok\n"); p != "ok" || n != 1 || cut {
		t.Fatalf("short = %q %d %v", p, n, cut)
	}
	var b strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	p, n, cut := toolPreview(b.String())
	if n != 10 || !cut || !strings.HasSuffix(p, "line 6") || strings.Contains(p, "line 7") {
		t.Fatalf("long = %q %d %v", p, n, cut)
	}
	wide := strings.Repeat("界", 400) // 1200 bytes on one line
	if p, n, cut := toolPreview(wide); n != 1 || !cut || len(p) > toolPreviewBytes || !strings.HasPrefix(wide, p) {
		t.Fatalf("wide = %d bytes, %d lines, %v", len(p), n, cut)
	}
}

func outputCore() *fakeCore {
	core := newFakeCore()
	var b strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&b, "test %02d passed\n", i)
	}
	sessions := core.Sessions()
	sessions[0].Items = []agent.Item{
		{ID: "u", Kind: agent.ItemUser, Text: "run the tests"},
		{ID: "t", Kind: agent.ItemTool, Title: "go test ./...", Text: b.String()},
		{ID: "a", Kind: agent.ItemAgent, Text: "All ten tests pass."},
	}
	core.replace(sessions)
	return core
}

func TestALongToolOutputOpensAndCloses(t *testing.T) {
	m := NewModel(outputCore())
	tt := newTester(t, m)
	// Tool output starts collapsed to a compact single-line row.
	if tt.HasText("test 01 passed") || tt.HasText("test 10 passed") {
		t.Fatalf("tool output should start collapsed; texts = %q", tt.Texts())
	}
	if err := tt.Click("go test ./..."); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("test 10 passed") {
		t.Fatal("the whole output does not show once opened")
	}
	if err := tt.Click(locales.ToolCollapse()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("test 10 passed") {
		t.Fatal("the output did not close")
	}
}

func TestRepliesAndOutputsCopy(t *testing.T) {
	m := NewModel(outputCore())
	tt := newTester(t, m)
	buttons := 0
	for _, a := range tt.AccessAll() {
		if a.Name == locales.CopyText() {
			buttons++
		}
	}
	if buttons != 2 {
		t.Fatalf("copy buttons = %d, want one for the output and one for the reply", buttons)
	}
	clickLastNamed(t, tt, locales.CopyText()) // the reply's
	if tt.Clipboard() != "All ten tests pass." {
		t.Fatalf("clipboard = %q", tt.Clipboard())
	}
	tt.Frame()
	if !hasAccess(tt, locales.CopiedText()) {
		t.Fatal("a copied reply does not say so")
	}
}

func TestThinkingBlockShowsLiveAndCollapsesWhenDone(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Status = agent.StatusWorking
	sessions[0].Items = []agent.Item{
		{ID: "u", Kind: agent.ItemUser, Text: "explain"},
		{ID: "th1", Kind: agent.ItemThinking, Text: "First line summary\nSecond hidden line"},
	}
	sessions[0].Live = &agent.Item{ID: "th2", Kind: agent.ItemThinking, Text: "Live reasoning\nStill thinking"}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)
	// Finished thinking is collapsed (shows first line, hides second line).
	if !tt.HasText("First line summary") || tt.HasText("Second hidden line") {
		t.Fatalf("finished thinking should start collapsed; texts = %q", tt.Texts())
	}
	// Streaming thinking is expanded by default.
	if !tt.HasText("Still thinking") {
		t.Fatalf("streaming thinking should show live; texts = %q", tt.Texts())
	}
	// Clicking finished thinking opens it.
	if err := tt.Click(locales.ThinkingLabel()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Second hidden line") {
		t.Fatal("finished thinking did not expand on click")
	}
	// Clicking again collapses it.
	if err := tt.Click(locales.ThinkingLabel()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Second hidden line") {
		t.Fatal("finished thinking did not collapse on second click")
	}
}

func TestCleanThinkingSummaryStripsMarkdownNoise(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"**Checking secret field masking**\nDetails...", "Checking secret field masking"},
		{"### Preparing a review helper\nMore text", "Preparing a review helper"},
		{"- `Verifying core runtime logic`", "Verifying core runtime logic"},
		{"Plain reasoning line", "Plain reasoning line"},
	}
	for _, tc := range cases {
		if got := cleanThinkingSummary(tc.in); got != tc.want {
			t.Errorf("cleanThinkingSummary(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// named are the elements whose accessible name is name, in order.
func named(tt *ui.Tester, name string) []ui.AccessInfo {
	var out []ui.AccessInfo
	for _, a := range tt.AccessAll() {
		if a.Name == name {
			out = append(out, a)
		}
	}
	return out
}

func hasAccess(tt *ui.Tester, name string) bool { return len(named(tt, name)) > 0 }

// clickLastNamed clicks the last element named name.
func clickLastNamed(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	all := named(tt, name)
	if len(all) == 0 {
		t.Fatalf("nothing named %q", name)
	}
	b := all[len(all)-1].Bounds
	tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
}

func TestParseReplySegmentsCodexVisualizeAndStreaming(t *testing.T) {
	raw := "我做了两种交互原型，可以切换体验。\n\n\ue200visualize\ue202{\"path\":\"/tmp/gode-plugin-navigator.html\",\"mode\":\"wide\"}\ue201\n\n我更推荐第一种「侧栏目录」。"
	segs := parseReplySegments(raw, false)
	if len(segs) != 3 {
		t.Fatalf("segments = %d (%+v), want 3", len(segs), segs)
	}
	if segs[0].visualize != nil || !strings.Contains(segs[0].markdown, "两种交互原型") || strings.Contains(segs[0].markdown, "\ue200") {
		t.Fatalf("seg[0] = %+v", segs[0])
	}
	if segs[1].visualize == nil || segs[1].visualize.Path != "/tmp/gode-plugin-navigator.html" || segs[1].visualize.Mode != "wide" {
		t.Fatalf("seg[1] = %+v", segs[1])
	}
	if segs[2].visualize != nil || !strings.Contains(segs[2].markdown, "侧栏目录") {
		t.Fatalf("seg[2] = %+v", segs[2])
	}

	// Partial streaming directive must be hidden instead of leaking control glyphs.
	partial := "正在生成原型：\n\n\ue200visualize\ue202{\"path\":\"/tmp/a.ht"
	streamSegs := parseReplySegments(partial, true)
	if len(streamSegs) != 1 || strings.Contains(streamSegs[0].markdown, "\ue200") || strings.Contains(streamSegs[0].markdown, "visualize") {
		t.Fatalf("streamSegs = %+v, want clean prefix without partial token", streamSegs)
	}
}

func TestVisualizeDirectiveCardOpensEmbeddedWebPreviewAndExternalBrowser(t *testing.T) {
	dir := t.TempDir()
	protoPath := filepath.Join(dir, "dist", "prototypes", "gode-plugin-navigator.html")
	if err := os.MkdirAll(filepath.Dir(protoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(protoPath, []byte("<!doctype html><html><body>Prototype</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Cwd = dir
	sessions[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "做个原型"},
		{
			ID:   "a1",
			Kind: agent.ItemAgent,
			Text: fmt.Sprintf("我做了两种交互原型。\n\n\ue200visualize\ue202{\"path\":%q,\"mode\":\"wide\"}\ue201\n\n点击上方预览即可体验。", protoPath),
		},
	}
	core.replace(sessions)

	fake := &fakeWebPreviewBrowser{}
	var externalURLs []string
	m := NewModel(core)
	m.SetWebPreviewFactory(func() (WebPreviewBrowser, error) { return fake, nil })
	m.openExternal = func(u string) error {
		externalURLs = append(externalURLs, u)
		return nil
	}
	tt := newTester(t, m)

	// Card renders filename, relative path, and mode tag without leaking raw control characters.
	if !tt.HasText("gode-plugin-navigator.html") || !tt.HasText("dist/prototypes/gode-plugin-navigator.html") || !tt.HasText("wide") {
		t.Fatalf("expected visualize card metadata; texts=%v", tt.Texts())
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "\ue200") || strings.Contains(txt, "\ue202") || strings.Contains(txt, "\ue201") {
			t.Fatalf("leaked private-use marker in rendered text: %q", txt)
		}
	}

	// Clicking Preview opens the local prototype in the embedded WebView.
	if err := tt.Click(locales.VisualizeOpenEmbedded()); err != nil {
		t.Fatalf("click Preview button: %v", err)
	}
	tt.Frame()
	if !m.webPreview.active || len(fake.navigated) != 1 || !strings.HasPrefix(fake.navigated[0], "file://") || !strings.HasSuffix(fake.navigated[0], "/gode-plugin-navigator.html") {
		t.Fatalf("embedded preview state active=%v navigated=%v", m.webPreview.active, fake.navigated)
	}

	// Clicking Browser opens the prototype in the system external browser.
	if err := tt.Click(locales.VisualizeOpenBrowser() + " gode-plugin-navigator.html"); err != nil {
		t.Fatalf("click Browser button: %v", err)
	}
	tt.Frame()
	if len(externalURLs) != 1 || !strings.HasPrefix(externalURLs[0], "file://") || !strings.HasSuffix(externalURLs[0], "/gode-plugin-navigator.html") {
		t.Fatalf("externalURLs = %v", externalURLs)
	}
}

func TestExtractToolURLsSkipsXMLNamespaceURIs(t *testing.T) {
	out := `<svg xmlns="http://www.w3.org/2000/svg"></svg> Server ready at http://localhost:5173/app`
	got := extractToolURLs(out)
	if len(got) != 1 || got[0] != "http://localhost:5173/app" {
		t.Fatalf("extractToolURLs = %v, want [http://localhost:5173/app]", got)
	}
}

func TestParseReplySegmentsSuppressesNonVisualizeDirectives(t *testing.T) {
	raw := strings.Join([]string{
		"Go 1.24 supports tool directives\ue200cite\ue202turn0search0\ue202turn0search3\ue201 cleanly.",
		"See file\ue200filecite\ue202turn1file0\ue201 and entity\ue200entity\ue202[\"org\",\"OpenAI\",0]\ue201 and nav\ue200navlist\ue202items\ue202id1\ue201.",
		"Malformed\ue200visualize\ue202{not-json}\ue201 and bare\ue200unknown\ue201 end.",
	}, "\n")

	segs := parseReplySegments(raw, false)
	if len(segs) != 1 || segs[0].visualize != nil {
		t.Fatalf("expected single markdown segment, got %+v", segs)
	}
	md := segs[0].markdown
	for _, forbidden := range []string{"\ue200", "\ue201", "\ue202", "turn0search0", "turn0search3", "turn1file0", "OpenAI", "navlist", "not-json", "unknown"} {
		if strings.Contains(md, forbidden) {
			t.Fatalf("markdown leaked %q in %q", forbidden, md)
		}
	}
	want := "Go 1.24 supports tool directives cleanly.\nSee file and entity and nav.\nMalformed and bare end."
	if md != want {
		t.Fatalf("markdown = %q, want %q", md, want)
	}
}

func TestParseReplySegmentsStreamingSuppressesAnyIncompleteDirective(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"lone start", "Working on it\ue200", "Working on it"},
		{"partial cite", "Result\ue200cite\ue202turn0se", "Result"},
		{"partial filecite", "Checked\ue200filecite\ue202turn1file", "Checked"},
		{"partial entity", "About \ue200entity\ue202[\"book\"", "About "},
		{"partial navlist", "Links\ue200navlist\ue202turn0", "Links"},
		{"partial visualize", "Preview:\n\n\ue200visualize\ue202{\"path\":\"/tmp/a.ht", "Preview:\n\n"},
		{"complete cite then partial cite", "Alpha\ue200cite\ue202turn0search0\ue201 beta\ue200cite\ue202turn0", "Alpha beta"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			segs := parseReplySegments(tc.in, true)
			if len(segs) != 1 || segs[0].visualize != nil {
				t.Fatalf("segs = %+v, want 1 markdown segment", segs)
			}
			if segs[0].markdown != tc.want {
				t.Fatalf("markdown = %q, want %q", segs[0].markdown, tc.want)
			}
			for _, bad := range []string{"\ue200", "\ue201", "\ue202"} {
				if strings.Contains(segs[0].markdown, bad) {
					t.Fatalf("leaked PUA glyph %q in %q", bad, segs[0].markdown)
				}
			}
		})
	}
}

func TestParseReplySegmentsFencedCodeBlocksPreserved(t *testing.T) {
	backtickDoc := strings.Join([]string{
		"Use this directive format:",
		"",
		"```text",
		"\ue200visualize\ue202{\"path\":\"/tmp/example.html\",\"mode\":\"wide\"}\ue201",
		"```",
		"",
		"And with tildes:",
		"",
		"~~~markdown",
		"\ue200visualize\ue202{\"path\":\"/tmp/other.html\"}\ue201",
		"\ue200cite\ue202turn0search0\ue201",
		"~~~",
		"",
		"Real preview below:",
		"",
		"\ue200visualize\ue202{\"path\":\"/tmp/real.html\",\"mode\":\"wide\"}\ue201",
		"",
		"Inline ```code``` span does not open a fence.",
		"Cited fact\ue200cite\ue202turn0search1\ue201.",
	}, "\n")

	segs := parseReplySegments(backtickDoc, false)
	if len(segs) != 3 {
		t.Fatalf("segments = %d (%+v), want 3 (md, visualize, md)", len(segs), segs)
	}
	if segs[0].visualize != nil {
		t.Fatalf("seg[0] should be markdown, got %+v", segs[0])
	}
	if !strings.Contains(segs[0].markdown, "```text\n\ue200visualize\ue202{\"path\":\"/tmp/example.html\",\"mode\":\"wide\"}\ue201\n```") {
		t.Fatalf("backtick fenced block was corrupted:\n%s", segs[0].markdown)
	}
	if !strings.Contains(segs[0].markdown, "~~~markdown\n\ue200visualize\ue202{\"path\":\"/tmp/other.html\"}\ue201\n\ue200cite\ue202turn0search0\ue201\n~~~") {
		t.Fatalf("tilde fenced block was corrupted:\n%s", segs[0].markdown)
	}
	if segs[1].visualize == nil || segs[1].visualize.Path != "/tmp/real.html" {
		t.Fatalf("seg[1] = %+v, want visualize for /tmp/real.html", segs[1])
	}
	if segs[2].visualize != nil || strings.Contains(segs[2].markdown, "turn0search1") || !strings.Contains(segs[2].markdown, "Cited fact.") {
		t.Fatalf("seg[2] = %+v, want cite stripped after inline triple-backtick span", segs[2])
	}
}

func TestCleanReplyPlainTextAndActionsNoPUALeak(t *testing.T) {
	raw := "Implemented fix\ue200cite\ue202turn0search0\ue202turn0search3\ue201.\n\n" +
		"\ue200visualize\ue202{\"path\":\"/tmp/demo.html\",\"title\":\"Interactive Demo\",\"mode\":\"wide\"}\ue201\n\n" +
		"Verified output\ue200filecite\ue202turn0file1\ue201."

	got := cleanReplyPlainText(raw)
	want := "Implemented fix.\n\nInteractive Demo (/tmp/demo.html)\n\nVerified output."
	if got != want {
		t.Fatalf("cleanReplyPlainText = %q, want %q", got, want)
	}
	for _, bad := range []string{"\ue200", "\ue201", "\ue202", "turn0search0", "turn0search3", "turn0file1"} {
		if strings.Contains(got, bad) {
			t.Fatalf("cleanReplyPlainText leaked %q in %q", bad, got)
		}
	}

	// Plain text fast-path stays identical.
	if plain := cleanReplyPlainText("Normal reply."); plain != "Normal reply." {
		t.Fatalf("plain = %q", plain)
	}

	// Verify copy, quote, translate, and distill-to-KB never leak raw PUA bytes.
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Provider = agent.Codex
	sessions[0].Items = []agent.Item{
		{ID: "u1", Kind: agent.ItemUser, Text: "Build prototype"},
		{ID: "a1", Kind: agent.ItemAgent, Text: raw},
	}
	core.replace(sessions)

	m := NewModel(core)
	var translatedInput string
	m.translateText = func(src, _ string) (string, error) {
		translatedInput = src
		return "Translated", nil
	}
	var distillPrompt string
	m.predictors = map[agent.Provider]Predictor{
		agent.Codex: func(_ context.Context, prompt string, _ []string) (string, error) {
			distillPrompt = prompt
			return `{"title":"Clean note","category":"convention","content":"No PUA bytes"}`, nil
		},
	}

	tt := newTester(t, m)
	// 1. Copy button
	clickLastNamed(t, tt, locales.CopyText())
	if tt.Clipboard() != want {
		t.Fatalf("clipboard = %q, want %q", tt.Clipboard(), want)
	}

	// 2. Quote into composer
	m.quoteIntoComposer(sessions[0].ID, raw)
	draft := m.pendingDraft[sessions[0].ID]
	if strings.ContainsAny(draft, "\ue200\ue201\ue202") || strings.Contains(draft, "turn0search0") || !strings.Contains(draft, "Implemented fix.") {
		t.Fatalf("quote draft leaked PUA or lost text: %q", draft)
	}

	// 3. Translate
	m.toggleReplyTranslation(sessions[0], rowKey(sessions[0].ID, "a1"), raw)
	if translatedInput != want {
		t.Fatalf("translatedInput = %q, want %q", translatedInput, want)
	}

	// 4. Distill to KB (both prompt and heuristic fallback)
	m.distillReplyToMemory(sessions[0], sessions[0].Items[1])
	if strings.ContainsAny(distillPrompt, "\ue200\ue201\ue202") || strings.Contains(distillPrompt, "turn0search0") || !strings.Contains(distillPrompt, "Implemented fix.") {
		t.Fatalf("distill prompt leaked PUA: %q", distillPrompt)
	}
	_, fallbackBody := heuristicDistillItems(sessions[0], sessions[0].Items)
	if strings.ContainsAny(fallbackBody, "\ue200\ue201\ue202") || strings.Contains(fallbackBody, "turn0search0") {
		t.Fatalf("heuristicDistillItems leaked PUA: %q", fallbackBody)
	}
}

func TestCleanUserBubbleTextAndRendering(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "normal plain message untouched",
			raw:  "Fix the sidebar width and keep spacing tidy.",
			want: "Fix the sidebar width and keep spacing tidy.",
		},
		{
			name: "normal message with angle brackets untouched",
			raw:  "if a < b && c > d {\n  return <div>ok</div>\n}",
			want: "if a < b && c > d {\n  return <div>ok</div>\n}",
		},
		{
			name: "question reply with question and answer",
			raw:  `<send_user_message_question_reply>[{"question":"Which layout?","answer":"Sidebar"},{"question":"Add unit tests?","answer":"Yes"}]</send_user_message_question_reply>`,
			want: "Which layout?: Sidebar\nAdd unit tests?: Yes",
		},
		{
			name: "question reply with title and answers array",
			raw:  "<send_user_message_question_reply>\n[{\"title\":\"Target platforms\",\"answers\":[\"macOS\",\"Linux\"]}]\n</send_user_message_question_reply>",
			want: "Target platforms: macOS, Linux",
		},
		{
			name: "pasted content with attributes unwrapped",
			raw:  "Check this trace:\n<pasted_content type=\"text\" lines=\"2\">\npanic: nil pointer\ngoroutine 1\n</pasted_content>",
			want: "Check this trace:\npanic: nil pointer\ngoroutine 1",
		},
		{
			name: "pasted content with indexed tag unwrapped",
			raw:  "<pasted_content_1>\nSELECT * FROM orders;\n</pasted_content_1>",
			want: "SELECT * FROM orders;",
		},
		{
			name: "system reminder stripped from message",
			raw:  "<system-reminder>\nInternal IDE state\n</system-reminder>\n\nPlease review my diff.",
			want: "Please review my diff.",
		},
		{
			name: "system reminder only yields empty",
			raw:  "<system-reminder>only internal context</system-reminder>",
			want: "",
		},
		{
			name: "combined system reminder and pasted content",
			raw:  "<system-reminder>hidden</system-reminder>\nLook at:\n<pasted_content lines=\"1\">foo=bar</pasted_content>\n<system-reminder>tail</system-reminder>",
			want: "Look at:\nfoo=bar",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanUserBubbleText(tc.raw); got != tc.want {
				t.Fatalf("cleanUserBubbleText(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}

	// Render persisted protocol XML inside a real transcript and ensure clean text displays.
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Items = []agent.Item{
		{
			ID:   "u-q",
			Kind: agent.ItemUser,
			Text: `<send_user_message_question_reply>[{"question":"Deploy mode","answer":"Canary"}]</send_user_message_question_reply>`,
		},
		{
			ID:   "u-p",
			Kind: agent.ItemUser,
			Text: "<system-reminder>internal context</system-reminder>\nCheck:\n<pasted_content lines=\"1\">stack trace line</pasted_content>",
		},
		{ID: "a1", Kind: agent.ItemAgent, Text: "Done."},
	}
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)
	if !tt.HasText("Deploy mode: Canary") || !tt.HasText("stack trace line") {
		t.Fatalf("expected sanitized user bubbles; texts = %q", tt.Texts())
	}
	for _, txt := range tt.Texts() {
		for _, rawTag := range []string{"<send_user_message_question_reply>", "<pasted_content", "<system-reminder>"} {
			if strings.Contains(txt, rawTag) {
				t.Fatalf("leaked raw protocol XML %q in rendered text: %q", rawTag, txt)
			}
		}
	}
}
