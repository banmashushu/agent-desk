package view

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"agent-desk/internal/agent"
)

func previewPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 20))
	img.Set(0, 0, color.RGBA{G: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A's preview "View in Chrome" must ask for A's tab even when B acted last.
func TestChromePreviewFocusUsesOwningSession(t *testing.T) {
	core := newFakeCore()
	core.sessions = []agent.Snapshot{
		{ID: "sess-a", Title: "A", Provider: agent.Claude, Status: agent.StatusWorking},
		{ID: "sess-b", Title: "B", Provider: agent.Codex, Status: agent.StatusWorking},
	}
	model := NewModel(core)
	model.background = func(f func()) { f() }
	var focused []string
	model.settings.hooks = &Settings{Automation: AutomationHooks{
		FocusChromeTab: func(sid string) error {
			focused = append(focused, sid)
			return nil
		},
	}}
	model.UpdateChromePreview(ChromeLiveFrame{Active: true, SessionID: "sess-a", Host: "a.example.invalid", PNG: previewPNG(t)})
	model.UpdateChromePreview(ChromeLiveFrame{Active: true, SessionID: "sess-b", Host: "b.example.invalid", PNG: previewPNG(t)})

	model.Select("sess-a")
	e := model.visibleChromePreview()
	if e == nil || e.sessionID != "sess-a" {
		t.Fatalf("expected A's preview visible, got %+v", e)
	}
	model.focusChromePreview(e.sessionID)
	if len(focused) != 1 || focused[0] != "sess-a" {
		t.Fatalf("focus must target the preview owner sess-a, got %v", focused)
	}
}

// Releasing A clears only A's preview; B's live preview stays.
func TestChromePreviewReleaseOfOneSessionKeepsOther(t *testing.T) {
	model := NewModel(newFakeCore())
	model.UpdateChromePreview(ChromeLiveFrame{Active: true, SessionID: "sess-a", PNG: previewPNG(t)})
	model.UpdateChromePreview(ChromeLiveFrame{Active: true, SessionID: "sess-b", PNG: previewPNG(t)})
	model.UpdateChromePreview(ChromeLiveFrame{Released: true, SessionID: "sess-a"})
	if _, ok := model.chromePreview.bySession["sess-a"]; ok {
		t.Fatalf("A's preview must be gone")
	}
	if e, ok := model.chromePreview.bySession["sess-b"]; !ok || !e.active {
		t.Fatalf("B's live preview must stay active")
	}
}
