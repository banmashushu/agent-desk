package view

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

func writeTestPNG(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 120, B: 240, A: 255})
		}
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSidebarPinIconClicksToUnpin(t *testing.T) {
	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Pinned = true
	core.replace(sessions)

	m := NewModel(core)
	tt := newTester(t, m)

	if err := tt.Click(locales.UnpinSession() + " " + sessions[0].ID); err != nil {
		t.Fatalf("click pin icon to unpin: %v", err)
	}
	tt.Frame()
	if m.Sessions()[0].Pinned {
		t.Fatalf("expected session to be unpinned after clicking sidebar pin icon")
	}
}

func TestLargePasteCollapsesIntoChipAndLongUserMessageCollapses(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	var big strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&big, "log line %02d: something interesting happened\n", i)
	}
	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.Text, []byte(big.String())))))
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()

	chipLbl := locales.PasteChipLabel("20")
	if !tt.HasText(chipLbl) {
		t.Fatalf("expected collapsed paste chip %q; texts = %q", chipLbl, tt.Texts())
	}
	if *m.draft("s-claude") != "" {
		t.Fatalf("expected composer text box to stay clean, got %q", *m.draft("s-claude"))
	}

	// Clicking chip opens paste preview modal.
	if err := tt.Click(chipLbl); err != nil {
		t.Fatalf("click paste chip: %v", err)
	}
	tt.Frame()
	if !m.pastePreview.open || !tt.HasText("log line 20") {
		t.Fatalf("expected paste preview modal open with full text")
	}
	m.pastePreview.open = false
	tt.Frame()

	// Typing a short note + sending combines both cleanly and collapses long sent bubble.
	*m.draft("s-claude") = "Please inspect:"
	if err := m.SendDraft(); err != nil {
		t.Fatal(err)
	}
	sent := core.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].text, "Please inspect:") || !strings.Contains(sent[0].text, "log line 20") {
		t.Fatalf("unexpected combined sent message: %+v", sent)
	}

	// Render sent long user message (already appended by SendDraft) -> collapsed by default, expands on click.
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()

	if tt.HasText("log line 20") {
		t.Fatalf("long sent user message should start collapsed")
	}
	expandLbl := locales.UserMsgExpand("22")
	if err := tt.Click(expandLbl); err != nil {
		t.Fatalf("click expand user message %q: %v (texts=%q)", expandLbl, err, tt.Texts())
	}
	tt.Advance(time.Second)
	if !tt.HasText("log line 20") {
		t.Fatalf("expected expanded user message to show full text")
	}
}

func TestImageAttachmentShowsThumbnailAndOpensPreviewModal(t *testing.T) {
	dir := t.TempDir()
	imgPath := writeTestPNG(t, dir, "preview-shot.png", 120, 80)

	core := newFakeCore()
	sessions := core.Sessions()
	sessions[0].Items = append(sessions[0].Items, agent.Item{
		ID:    "u-img",
		Kind:  agent.ItemUser,
		Text:  "check this screenshot",
		Files: []string{imgPath},
	})
	core.replace(sessions)

	m := NewModel(core)
	m.attach("s-claude", []string{imgPath})
	tt := newTester(t, m)

	// Clicking sent image thumbnail opens full-size image preview modal.
	if err := tt.Click(locales.ImagePreviewTitle() + " preview-shot.png"); err != nil {
		t.Fatalf("click sent image thumbnail: %v", err)
	}
	tt.Frame()
	if !m.imagePreview.open || !tt.HasText("120 × 80 px") {
		t.Fatalf("expected image preview modal with dimensions; open=%v texts=%q", m.imagePreview.open, tt.Texts())
	}
}

func TestNewBuildReadyPillTriggersRelaunch(t *testing.T) {
	r := newSettingsRig(t)
	relaunched := false
	r.m.settings.hooks.Relaunch = func() { relaunched = true }
	r.m.SetNewBuildReady(true)

	tt := newTester(t, r.m)
	if err := tt.Click(locales.AppNewBuildReady()); err != nil {
		t.Fatalf("click new build relaunch pill: %v", err)
	}
	if !relaunched {
		t.Fatalf("expected Relaunch callback to run")
	}
}
