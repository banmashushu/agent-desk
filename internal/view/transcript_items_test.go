package view

import (
	"fmt"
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
