package view

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	wfengine "agent-desk/internal/workflow"
	"agent-desk/locales"
)

func pasteIntoComposer(t *testing.T, tt *ui.Tester, payload string) {
	t.Helper()
	tt.SetClipboard(payload)
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
}

func writeGrayPNG(t *testing.T, p string, w, h int) {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAgentHandOffCarriesThePastedTextAndConsumesTheChip(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.addAgentTargets("s-claude", agent.Codex)
	tt := newTester(t, m)
	typeInComposer(t, tt, "analyze ")
	payload := strings.Repeat("line\n", 12)
	pasteIntoComposer(t, tt, payload)
	if !tt.HasText(locales.PasteChipLabel("12")) {
		t.Fatal("the paste did not collapse into a chip")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(core.handed) != 1 {
		t.Fatalf("handed on %d times, want 1", len(core.handed))
	}
	want := "analyze\n\n" + strings.TrimRight(payload, "\n")
	if got := core.handed[0].task; got != want {
		t.Fatalf("handed task = %q, want %q", got, want)
	}
	if n := len(m.pastedBlocks["s-claude"]); n != 0 {
		t.Fatalf("%d paste chips stayed behind after the hand-off", n)
	}
}

func TestPasteReplacesTheSelectedDraftText(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	typeInComposer(t, tt, "OLD PROMPT")
	tt.Key(ui.Cmd, ui.KeyA)
	payload := strings.Repeat("replacement\n", 12)
	pasteIntoComposer(t, tt, payload)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	sent := core.sentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %v", sent)
	}
	if want := strings.TrimRight(payload, "\n"); sent[0].text != want {
		t.Fatalf("sent %q, want the paste in place of the selection %q", sent[0].text, want)
	}
}

func TestPasteKeepsItsPlaceBeforeTextTypedAfterIt(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	typeInComposer(t, tt, "")
	payload := strings.Repeat("start\n", 12)
	pasteIntoComposer(t, tt, payload)
	tt.Type("postscript")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	sent := core.sentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %v", sent)
	}
	if want := strings.TrimRight(payload, "\n") + "\n\npostscript"; sent[0].text != want {
		t.Fatalf("sent %q, want %q", sent[0].text, want)
	}
}

func TestPasteKeepsItsPlaceBetweenTypedText(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	typeInComposer(t, tt, "before ")
	payload := strings.Repeat("middle\n", 12)
	pasteIntoComposer(t, tt, payload)
	tt.Type(" after")
	tt.Frame()
	if got, want := m.composeMessageText("s-claude", *m.draft("s-claude")), "before\n\n"+strings.TrimRight(payload, "\n")+"\n\nafter"; got != want {
		t.Fatalf("composed %q, want %q", got, want)
	}
}

func TestWorkflowTemplateFillsItsTaskSlotWithThePaste(t *testing.T) {
	r := workflowsRig(t)
	saved, err := r.m.settings.hooks.Workflows.Save(config.WorkflowGraph{
		Name: "Review Flow",
		Nodes: []config.WorkflowNode{
			{ID: "in", Kind: config.NodeInput, Title: "Task Input"},
			{ID: "rev", Kind: config.NodeAgent, Title: "Reviewer", Provider: "auto", Prompt: "BEGIN {{task}} END"},
		},
		Edges: []config.WorkflowEdge{{ID: "e1", From: "in", To: "rev"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var started wfengine.RunRequest
	r.m.settings.hooks.WorkflowsRun.Start = func(_ context.Context, req wfengine.RunRequest) (wfengine.RunRecord, error) {
		started = req
		return wfengine.RunRecord{ID: "run-paste-1", WorkflowID: req.Graph.ID, WorkflowName: req.Graph.Name, Task: req.Task, Status: wfengine.RunRunning, Graph: req.Graph}, nil
	}
	r.m.setWorkflowTarget("s-claude", saved.ID)
	tt := newTester(t, r.m)
	typeInComposer(t, tt, "")
	payload := strings.Repeat("clause\n", 12)
	pasteIntoComposer(t, tt, payload)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	want := strings.TrimRight(payload, "\n")
	if !r.m.wfCanvas.open || started.Graph.ID != saved.ID || started.Task != want {
		t.Fatalf("started = (open=%v id=%q task=%q), want (%q, %q)", r.m.wfCanvas.open, started.Graph.ID, started.Task, saved.ID, want)
	}
	if n := len(r.m.pastedBlocks["s-claude"]); n != 0 {
		t.Fatalf("%d paste chips stayed behind after the workflow went", n)
	}
}

func TestFailedHandOffLeavesANewPasteDraftAlone(t *testing.T) {
	core := newFakeCore()
	m, pending := pendingModel(core)
	m.addAgentTargets("s-claude", agent.Codex)
	tt := newTester(t, m)
	typeInComposer(t, tt, "old task")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(*pending) != 1 {
		t.Fatalf("pending jobs = %d, want 1", len(*pending))
	}
	payload := strings.Repeat("new parent task\n", 12)
	pasteIntoComposer(t, tt, payload)
	core.mu.Lock()
	core.delegateErr = errors.New("could not make worktree")
	core.mu.Unlock()
	(*pending)[0]()
	tt.Frame()
	if d := *m.draft("s-claude"); strings.Contains(d, "old task") {
		t.Fatalf("the failed hand-off wrote its task over the new draft: %q", d)
	}
	if tg, ok := m.composerTargets["s-claude"]; ok {
		t.Fatalf("the failed hand-off put its recipients on the new draft: %+v", tg)
	}
	if n := len(m.pastedBlocks["s-claude"]); n != 1 {
		t.Fatalf("paste chips = %d, want the new one", n)
	}
	if !tt.HasText(locales.DelegateFailed()) {
		t.Fatalf("no word that the hand-off failed: %s", tt.Texts())
	}
	core.mu.Lock()
	core.delegateErr = nil
	core.mu.Unlock()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(*pending) != 1 || len(core.handed) != 0 {
		t.Fatalf("the new draft was handed on: pending=%d handed=%v", len(*pending), core.handed)
	}
	sent := core.sentMessages()
	if len(sent) != 1 || sent[0].text != strings.TrimRight(payload, "\n") {
		t.Fatalf("sent %v, want only the new paste to the session", sent)
	}
}

func TestFailedHandOffGivesBackItsPasteWhenTheComposerIsEmpty(t *testing.T) {
	core := newFakeCore()
	m, pending := pendingModel(core)
	m.addAgentTargets("s-claude", agent.Codex)
	tt := newTester(t, m)
	typeInComposer(t, tt, "")
	payload := strings.Repeat("log\n", 12)
	pasteIntoComposer(t, tt, payload)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(m.pastedBlocks["s-claude"]) != 0 {
		t.Fatal("the paste stayed in the composer as it was handed on")
	}
	core.mu.Lock()
	core.delegateErr = errors.New("could not make worktree")
	core.mu.Unlock()
	(*pending)[0]()
	tt.Frame()
	if len(m.pastedBlocks["s-claude"]) != 1 || len(m.composerTargets["s-claude"].agents) != 1 {
		t.Fatalf("the failed hand-off did not come back: chips=%d tags=%+v", len(m.pastedBlocks["s-claude"]), m.composerTargets["s-claude"])
	}
}

func TestArchivingKeepsAFileAndPasteDraft(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.attach("s-claude", []string{filepath.Join(t.TempDir(), "example.txt")})
	tt := newTester(t, m)
	typeInComposer(t, tt, "")
	pasteIntoComposer(t, tt, strings.Repeat("start\n", 12))
	if err := core.Archive("s-claude"); err != nil {
		t.Fatal(err)
	}
	m.Refresh()
	if err := core.Unarchive("s-claude"); err != nil {
		t.Fatal(err)
	}
	m.Refresh()
	m.Select("s-claude")
	tt.Frame()
	if len(m.attached["s-claude"]) != 1 || len(m.pastedBlocks["s-claude"]) != 1 {
		t.Fatalf("after unarchive files=%v chips=%d, want both kept", m.attached["s-claude"], len(m.pastedBlocks["s-claude"]))
	}
}

func TestRewrittenImageShowsItsNewPixelsWhenAttachedAgain(t *testing.T) {
	p := filepath.Join(t.TempDir(), "diagram.png")
	writeGrayPNG(t, p, 160, 90)
	m := NewModel(newFakeCore())
	m.attach("s-claude", []string{p})
	tt := newTester(t, m)
	if err := tt.Click("diagram.png"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !tt.HasText("160 × 90 px") {
		t.Fatalf("preview did not open: %s", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(time.Second)
	m.detach("s-claude", p)
	tt.Frame()
	writeGrayPNG(t, p, 90, 160)
	// File systems with coarse timestamps may keep the mtime; the size
	// of this rewrite differs anyway, but make the change certain.
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	m.attach("s-claude", []string{p})
	tt.Frame()
	if err := tt.Click("diagram.png"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if tt.HasText("160 × 90 px") || !tt.HasText("90 × 160 px") {
		t.Fatalf("the preview shows the old picture: %s", tt.Texts())
	}
}

func TestClickingTheCenterOfASmallThumbnailOpensThePreview(t *testing.T) {
	p := filepath.Join(t.TempDir(), "icon.png")
	writeGrayPNG(t, p, 16, 16)
	m := NewModel(newFakeCore())
	m.attach("s-claude", []string{p})
	tt := newTester(t, m)
	thumb, ok := tt.Find("icon.png")
	if !ok {
		t.Fatal("missing thumbnail")
	}
	if _, ok := tt.Find(locales.AttachRemove("icon.png")); !ok {
		t.Fatal("missing remove button")
	}
	tt.ClickAt(thumb.X+thumb.W/2, thumb.Y+thumb.H/2)
	tt.Frame()
	if len(m.attached["s-claude"]) != 1 || !m.imagePreview.open {
		t.Fatalf("center click: files=%d lightbox=%v, want the file kept and the lightbox open", len(m.attached["s-claude"]), m.imagePreview.open)
	}
}

func TestSmallThumbnailCornerButtonStillRemovesTheImage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "icon.png")
	writeGrayPNG(t, p, 16, 16)
	m := NewModel(newFakeCore())
	m.attach("s-claude", []string{p})
	tt := newTester(t, m)
	if err := tt.Click(locales.AttachRemove("icon.png")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(m.attached["s-claude"]) != 0 || m.imagePreview.open {
		t.Fatalf("corner click: files=%d lightbox=%v, want the file removed", len(m.attached["s-claude"]), m.imagePreview.open)
	}
}

func TestImageThumbnailCacheHoldsADownscaledPicture(t *testing.T) {
	p := filepath.Join(t.TempDir(), "photo.png")
	writeGrayPNG(t, p, 4032, 3024)
	m := NewModel(newFakeCore())
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	src, w, h, ok := m.cachedImage(p)
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(m)
	if !ok {
		t.Fatal("not decoded")
	}
	if w != 4032 || h != 3024 {
		t.Fatalf("reported size %v×%v, want the picture's own 4032×3024", w, h)
	}
	if bw, bh := ui.ImageSize(src); max(bw, bh) > thumbMaxSide {
		t.Fatalf("cached thumbnail is %v×%v, want no side over %d", bw, bh, thumbMaxSide)
	}
	retained := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	if retained > 8<<20 {
		t.Fatalf("the cache retained %.1f MiB for one thumbnail", float64(retained)/(1<<20))
	}
}

func TestImageThumbnailCacheStaysWithinItsBudget(t *testing.T) {
	dir := t.TempDir()
	m := NewModel(newFakeCore())
	for i := range maxCachedImages + 8 {
		p := filepath.Join(dir, "img-"+string(rune('a'+i%26))+string(rune('a'+i/26))+".png")
		writeGrayPNG(t, p, 8, 8)
		if _, _, _, ok := m.cachedImage(p); !ok {
			t.Fatalf("image %d did not decode", i)
		}
	}
	if n := len(m.imageCache); n > maxCachedImages {
		t.Fatalf("cache holds %d images, want at most %d", n, maxCachedImages)
	}
}

// selectAllAndPaste types original, selects it all and pastes payload
// over it, leaving a paste chip in place of the text.
func selectAllAndPaste(t *testing.T, tt *ui.Tester, original, payload string) {
	t.Helper()
	typeInComposer(t, tt, original)
	tt.Key(ui.Cmd, ui.KeyA)
	pasteIntoComposer(t, tt, payload)
	if !tt.HasText(locales.PasteChipLabel("12")) {
		t.Fatal("the paste did not collapse into a chip")
	}
}

func TestUndoOfASelectionReplacingPasteWithdrawsTheChip(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	selectAllAndPaste(t, tt, "original text", strings.Repeat("replacement line\n", 12))
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if tt.HasText(locales.PasteChipLabel("12")) || len(m.pastedBlocks["s-claude"]) != 0 {
		t.Fatalf("the undone paste still shows: chips=%d", len(m.pastedBlocks["s-claude"]))
	}
	if d := *m.draft("s-claude"); d != "original text" {
		t.Fatalf("draft after undo = %q, want the original text", d)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	sent := core.sentMessages()
	if len(sent) != 1 || sent[0].text != "original text" {
		t.Fatalf("sent %v, want only the original text", sent)
	}
}

func TestRedoReappliesTheSelectionReplacingPaste(t *testing.T) {
	for _, redo := range []struct {
		name string
		mods ui.Modifiers
		key  ui.Key
	}{{"CmdShiftZ", ui.Cmd | ui.Shift, ui.KeyZ}, {"CmdY", ui.Cmd, ui.KeyY}} {
		t.Run(redo.name, func(t *testing.T) {
			core := newFakeCore()
			m := NewModel(core)
			tt := newTester(t, m)
			payload := strings.Repeat("replacement line\n", 12)
			selectAllAndPaste(t, tt, "original text", payload)
			tt.Key(ui.Cmd, ui.KeyZ)
			tt.Frame()
			tt.Key(redo.mods, redo.key)
			tt.Frame()
			if !tt.HasText(locales.PasteChipLabel("12")) || len(m.pastedBlocks["s-claude"]) != 1 {
				t.Fatalf("redo did not bring the paste back: chips=%d", len(m.pastedBlocks["s-claude"]))
			}
			if d := *m.draft("s-claude"); d != "" {
				t.Fatalf("draft after redo = %q, want the selection deleted again", d)
			}
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			sent := core.sentMessages()
			if want := strings.TrimRight(payload, "\n"); len(sent) != 1 || sent[0].text != want {
				t.Fatalf("sent %v, want only the paste", sent)
			}
		})
	}
}

func TestUndoneSelectionReplacingPasteStaysOffAHandOff(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.addAgentTargets("s-claude", agent.Codex)
	tt := newTester(t, m)
	selectAllAndPaste(t, tt, "original text", strings.Repeat("replacement line\n", 12))
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(core.handed) != 1 || core.handed[0].task != "original text" {
		t.Fatalf("handed %v, want only the original text", core.handed)
	}
}

func TestTypingUndoAndRedoAroundAPasteKeepThePaste(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	typeInComposer(t, tt, "intro")
	payload := strings.Repeat("body\n", 12)
	pasteIntoComposer(t, tt, payload)
	tt.Advance(2 * time.Second)
	tt.Type(" outro")
	tt.Frame()
	full := m.composeMessageText("s-claude", *m.draft("s-claude"))
	if want := "intro\n\n" + strings.TrimRight(payload, "\n") + "\n\noutro"; full != want {
		t.Fatalf("composed %q, want %q", full, want)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if d := *m.draft("s-claude"); d == "intro outro" {
		t.Fatal("undo did not take back the typing")
	}
	if len(m.pastedBlocks["s-claude"]) != 1 {
		t.Fatal("undoing typing withdrew the paste")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	tt.Frame()
	if got := m.composeMessageText("s-claude", *m.draft("s-claude")); got != full {
		t.Fatalf("after undo and redo composed %q, want %q", got, full)
	}
}

func TestTypingTheReplacedTextAgainKeepsThePaste(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	payload := strings.Repeat("long payload\n", 12)
	selectAllAndPaste(t, tt, "X", payload)
	tt.Type("X")
	tt.Frame()
	if len(m.pastedBlocks["s-claude"]) != 1 {
		t.Fatal("typing the replaced text again withdrew the paste")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	sent := core.sentMessages()
	if want := strings.TrimRight(payload, "\n") + "\n\nX"; len(sent) != 1 || sent[0].text != want {
		t.Fatalf("sent %v, want %q", sent, want)
	}
}

func TestDeletingAfterAnUndonePasteDoesNotBringItBack(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	selectAllAndPaste(t, tt, "old", strings.Repeat("withdrawn payload\n", 12))
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if len(m.pastedBlocks["s-claude"]) != 0 {
		t.Fatal("an ordinary deletion brought the undone paste back")
	}
	tt.Type("next instruction")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	sent := core.sentMessages()
	if len(sent) != 1 || sent[0].text != "next instruction" {
		t.Fatalf("sent %v, want only the new text", sent)
	}
}

func TestRedoAfterAnOrdinaryEditDoesNotBringAnUndonePasteBack(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	selectAllAndPaste(t, tt, "old", strings.Repeat("withdrawn payload\n", 12))
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	tt.Type("!")
	tt.Frame()
	tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	tt.Frame()
	if len(m.pastedBlocks["s-claude"]) != 0 {
		t.Fatal("a redo after a new edit brought the undone paste back")
	}
}

func TestMenuUndoAndRedoTakeThePasteBackAndBringItAgain(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	m.addAgentTargets("s-claude", agent.Codex)
	tt := newTester(t, m)
	payload := strings.Repeat("replacement line\n", 12)
	selectAllAndPaste(t, tt, "original text", payload)
	tt.Command("undo")
	tt.Frame()
	if len(m.pastedBlocks["s-claude"]) != 0 || *m.draft("s-claude") != "original text" {
		t.Fatalf("menu undo: chips=%d draft=%q", len(m.pastedBlocks["s-claude"]), *m.draft("s-claude"))
	}
	tt.Command("redo")
	tt.Frame()
	if len(m.pastedBlocks["s-claude"]) != 1 || *m.draft("s-claude") != "" {
		t.Fatalf("menu redo: chips=%d draft=%q", len(m.pastedBlocks["s-claude"]), *m.draft("s-claude"))
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if want := strings.TrimRight(payload, "\n"); len(core.handed) != 1 || core.handed[0].task != want {
		t.Fatalf("handed %v, want only the paste", core.handed)
	}
}
