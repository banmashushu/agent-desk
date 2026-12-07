package view

import (
	"fmt"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

type fakeWebPreviewConsoleBrowser struct {
	fakeWebPreviewBrowser
	onConsole func(WebPreviewConsoleEntry)
}

func (f *fakeWebPreviewConsoleBrowser) SetConsoleCallback(onLog func(entry WebPreviewConsoleEntry)) {
	f.onConsole = onLog
}

func TestWebPreviewConsoleCaptureDrawerSendAndClear(t *testing.T) {
	dir := t.TempDir()
	c := &fakeCore{
		sessions: []agent.Snapshot{{
			ID:       "s1",
			Provider: agent.Claude,
			Cwd:      dir,
			Title:    "Frontend Debug",
		}},
	}
	m := NewModel(c)
	fake := &fakeWebPreviewConsoleBrowser{}
	m.SetWebPreviewFactory(func() (WebPreviewBrowser, error) { return fake, nil })

	m.OpenWebPreviewURL("http://localhost:3000/checkout")
	if fake.onConsole == nil {
		t.Fatalf("expected SetConsoleCallback to be wired in ensureWebPreview")
	}

	tt := newTester(t, m)
	tt.Frame()
	if !tt.HasText("Console") {
		t.Fatalf("expected Console toolbar pill, got %q", tt.Texts())
	}

	// Emit a warning first -> amber badge showing Console (1).
	fake.onConsole(WebPreviewConsoleEntry{
		Level:     "warn",
		Message:   "Deprecated prop `legacyMode` passed to CheckoutForm",
		Source:    "http://localhost:3000/checkout",
		Timestamp: 1700000000001,
	})
	tt.Frame()
	if errCnt, warnCnt, total := m.webPreviewConsoleCounts(); errCnt != 0 || warnCnt != 1 || total != 1 {
		t.Fatalf("expected (0, 1, 1), got (%d, %d, %d)", errCnt, warnCnt, total)
	}
	if !tt.HasText("Console (1)") {
		t.Fatalf("expected badge Console (1), got %q", tt.Texts())
	}

	// Emit an uncaught JS error and a failed network request -> Console (3).
	fake.onConsole(WebPreviewConsoleEntry{
		Level:     "error",
		Message:   "TypeError: Cannot read properties of undefined (reading 'price')",
		Source:    "http://localhost:3000/assets/app.js:142:18",
		Timestamp: 1700000000002,
	})
	fake.onConsole(WebPreviewConsoleEntry{
		Level:     "network",
		Message:   "HTTP 500 Internal Server Error (POST http://localhost:3000/api/orders)",
		Source:    "POST http://localhost:3000/api/orders",
		Timestamp: 1700000000003,
	})
	tt.Frame()
	if errCnt, warnCnt, total := m.webPreviewConsoleCounts(); errCnt != 2 || warnCnt != 1 || total != 3 {
		t.Fatalf("expected (2, 1, 3), got (%d, %d, %d)", errCnt, warnCnt, total)
	}
	if !tt.HasText("Console (3)") {
		t.Fatalf("expected badge Console (3), got %q", tt.Texts())
	}

	// Click Console (3) to open the docked console drawer.
	if err := tt.Click("Console (3)"); err != nil {
		t.Fatalf("click Console (3): %v", err)
	}
	tt.Frame()
	if !m.webPreview.consoleOpen {
		t.Fatalf("expected consoleOpen to be true after clicking Console button")
	}
	for _, want := range []string{
		"Console & Network",
		"Send Errors to Agent",
		"Clear",
		"WARN",
		"ERR",
		"NET",
		"TypeError: Cannot read properties of undefined (reading 'price')",
		"HTTP 500 Internal Server Error (POST http://localhost:3000/api/orders)",
		"POST http://localhost:3000/api/orders",
	} {
		if !tt.HasText(want) {
			t.Errorf("expected drawer to display %q; texts=%q", want, tt.Texts())
		}
	}

	// Click "Send Errors to Agent" -> populates active session composer draft.
	if err := tt.Click("Send Errors to Agent"); err != nil {
		t.Fatalf("click Send Errors to Agent: %v", err)
	}
	tt.Frame()

	// Drain pendingDraft if already applied to draft, or inspect whichever holds it.
	draft := m.pendingDraft["s1"]
	if draft == "" {
		draft = *m.draft("s1")
	}
	for _, want := range []string{
		"[Web Preview Console & Network Errors]",
		"http://localhost:3000/checkout",
		"[ERR]",
		"[NET]",
		"[WARN]",
		"TypeError: Cannot read properties of undefined (reading 'price')",
		"http://localhost:3000/assets/app.js:142:18",
		"HTTP 500 Internal Server Error (POST http://localhost:3000/api/orders)",
		"POST http://localhost:3000/api/orders",
	} {
		if !strings.Contains(draft, want) {
			t.Errorf("expected composer draft to contain %q, got:\n%s", want, draft)
		}
	}

	// Click "Clear" -> empties log and resets badge back to "Console".
	if err := tt.Click("Clear"); err != nil {
		t.Fatalf("click Clear: %v", err)
	}
	tt.Frame()
	if len(m.webPreview.consoleLogs) != 0 {
		t.Fatalf("expected consoleLogs cleared, got %d entries", len(m.webPreview.consoleLogs))
	}
	if !tt.HasText("Console") || tt.HasText("Console (3)") {
		t.Fatalf("expected Console badge cleared, got %q", tt.Texts())
	}
}

func TestWebPreviewConsoleCapAndPromptLimit(t *testing.T) {
	dir := t.TempDir()
	c := &fakeCore{
		sessions: []agent.Snapshot{{
			ID:       "s1",
			Provider: agent.Claude,
			Cwd:      dir,
			Title:    "Cap Test",
		}},
	}
	m := NewModel(c)
	fake := &fakeWebPreviewConsoleBrowser{}
	m.SetWebPreviewFactory(func() (WebPreviewBrowser, error) { return fake, nil })
	m.OpenWebPreview()

	// Emit 125 entries -> FIFO cap should keep the newest 100 (#26..#125).
	for i := 1; i <= 125; i++ {
		fake.onConsole(WebPreviewConsoleEntry{
			Level:     "error",
			Message:   fmt.Sprintf("err-%03d", i),
			Source:    fmt.Sprintf("app.js:%d", i),
			Timestamp: int64(1700000000000 + i),
		})
	}

	if got := len(m.webPreview.consoleLogs); got != maxWebPreviewConsoleLogs {
		t.Fatalf("expected %d capped entries, got %d", maxWebPreviewConsoleLogs, got)
	}
	if first := m.webPreview.consoleLogs[0].Message; first != "err-026" {
		t.Fatalf("expected oldest retained entry to be err-026, got %q", first)
	}
	if last := m.webPreview.consoleLogs[len(m.webPreview.consoleLogs)-1].Message; last != "err-125" {
		t.Fatalf("expected newest retained entry to be err-125, got %q", last)
	}

	// Prompt formatter should include only the last 15 errors (#111..#125).
	prompt := formatWebPreviewConsolePrompt("http://localhost:3000", m.webPreview.consoleLogs)
	if strings.Contains(prompt, "err-110") {
		t.Errorf("expected err-110 excluded from last-15 prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "err-111") || !strings.Contains(prompt, "err-125") {
		t.Errorf("expected err-111..err-125 in prompt, got:\n%s", prompt)
	}
}

func TestWebPreviewConsoleMarshalsViaPost(t *testing.T) {
	dir := t.TempDir()
	c := &fakeCore{
		sessions: []agent.Snapshot{{
			ID:       "s1",
			Provider: agent.Claude,
			Cwd:      dir,
			Title:    "Post Marshal",
		}},
	}
	m := NewModel(c)
	var queued []func()
	m.post = func(fn func()) {
		queued = append(queued, fn)
	}
	fake := &fakeWebPreviewConsoleBrowser{}
	m.SetWebPreviewFactory(func() (WebPreviewBrowser, error) { return fake, nil })
	m.OpenWebPreview()

	fake.onConsole(WebPreviewConsoleEntry{
		Level:   "network",
		Message: "Fetch failed: TypeError: Load failed",
		Source:  "GET http://localhost:3000/api/me",
	})
	if len(m.webPreview.consoleLogs) != 0 {
		t.Fatalf("expected callback deferred to m.post, got %d entries immediately", len(m.webPreview.consoleLogs))
	}
	if len(queued) != 1 {
		t.Fatalf("expected 1 queued main-thread callback, got %d", len(queued))
	}
	queued[0]()
	if len(m.webPreview.consoleLogs) != 1 || m.webPreview.consoleLogs[0].Level != "network" {
		t.Fatalf("expected entry recorded after main-thread dispatch, got %+v", m.webPreview.consoleLogs)
	}
}
