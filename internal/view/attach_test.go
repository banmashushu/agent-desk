package view

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"agent-desk/internal/app"
	"agent-desk/locales"
)

func TestFilesDroppedOnTheSessionGoWithTheNextMessage(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)
	r, ok := tt.Find("Refactor the login flow")
	if !ok {
		t.Fatal("no transcript to drop on")
	}
	if !tt.DropFiles(r.X+r.W/2, r.Y+r.H/2, "/tmp/shot.png", "/tmp/spec.md", "/tmp/shot.png", "relative.txt") {
		t.Fatal("the session did not take the files")
	}
	tt.Advance(time.Second)
	if !slices.Equal(m.attached["s-claude"], []string{"/tmp/shot.png", "/tmp/spec.md"}) || !tt.HasText("shot.png") || !tt.HasText("spec.md") {
		t.Fatalf("attached %v, texts %q", m.attached["s-claude"], tt.Texts())
	}
	if err := tt.Click(locales.AttachRemove("spec.md")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.ComposerSend()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	sent := core.sentMessages()
	if len(sent) != 1 || sent[0].text != "" || !slices.Equal(sent[0].files, []string{"/tmp/shot.png"}) {
		t.Fatalf("sent = %+v", sent)
	}
	if len(m.attached["s-claude"]) != 0 {
		t.Fatal("the files stay after sending")
	}
}

func TestASentMessageShowsItsFiles(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	var revealed []string
	m.reveal = func(p string) { revealed = append(revealed, p) }
	tt := newTester(t, m)
	typeInComposer(t, tt, "what is")
	m.attach("s-claude", []string{"/tmp/a/diagram.png"})
	tt.Advance(time.Second)
	tt.Type(" this?") // the composer kept the focus as the file showed
	if err := tt.Click(locales.ComposerSend()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !tt.HasText("what is this?") {
		t.Fatalf("texts = %q", tt.Texts())
	}
	if err := tt.Click(locales.AttachReveal("diagram.png")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(revealed, []string{"/tmp/a/diagram.png"}) {
		t.Fatalf("revealed = %v", revealed)
	}
}

func TestAttachingStopsAtTheCap(t *testing.T) {
	m := NewModel(newFakeCore())
	var many []string
	for i := range app.MaxAttachments + 2 {
		many = append(many, fmt.Sprintf("/tmp/f%d", i))
	}
	m.attach("s-claude", many)
	if len(m.attached["s-claude"]) != app.MaxAttachments || len(m.toasts) != 1 || m.toasts[0].Title != locales.AttachTooMany(fmt.Sprint(app.MaxAttachments)) {
		t.Fatalf("attached %d, toasts %+v", len(m.attached["s-claude"]), m.toasts)
	}
	if !m.canSend("s-claude") || m.canSend("s-codex") {
		t.Fatal("canSend is wrong")
	}
}

func TestThePaperclipPicksFiles(t *testing.T) {
	m := NewModel(newFakeCore())
	tt := newTester(t, m)
	m.pickFiles = func() ([]string, error) { return []string{"/tmp/notes.txt"}, nil }
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.AttachFiles()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.attached["s-claude"], []string{"/tmp/notes.txt"}) {
		t.Fatalf("attached = %v", m.attached)
	}
	m.pickFiles = func() ([]string, error) { return nil, errors.New("no window") }
	tt.Advance(time.Second)
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.AttachFiles()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !tt.HasText(locales.AttachPickFailed()) {
		t.Fatalf("texts = %q", tt.Texts())
	}
}

func TestPickingRunsOffTheMainThread(t *testing.T) {
	m := NewModel(newFakeCore())
	var jobs, posted []func()
	m.background = func(f func()) { jobs = append(jobs, f) }
	m.post = func(f func()) { posted = append(posted, f) }
	m.pickFiles = func() ([]string, error) { return []string{"/tmp/x.go"}, nil }
	tt := newTester(t, m)
	if err := tt.Click(locales.ComposerMoreTools()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click(locales.AttachFiles()); err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || len(m.attached["s-claude"]) != 0 {
		t.Fatal("the picker ran on the main thread")
	}
	jobs[0]()
	posted[0]()
	if !slices.Equal(m.attached["s-claude"], []string{"/tmp/x.go"}) {
		t.Fatalf("attached = %v", m.attached)
	}
}

func TestPastingImageAndFilesAttachesThem(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	dir := t.TempDir()
	m.savePaste = func(png []byte) (string, error) { return savePastePNG(dir, png) }
	tt := newTester(t, m)

	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	rawPNG := []byte("\x89PNG\r\n\x1a\nfake-image")
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, rawPNG))))
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()

	files := m.attached["s-claude"]
	if len(files) != 1 || filepath.Dir(files[0]) != dir || filepath.Ext(files[0]) != ".png" {
		t.Fatalf("pasted image attached = %v", files)
	}
	got, err := os.ReadFile(files[0])
	if err != nil || !bytes.Equal(got, rawPNG) {
		t.Fatalf("saved png = %q, %v", got, err)
	}
	if !tt.HasText(filepath.Base(files[0])) {
		t.Fatalf("chip missing for %s; texts = %q", files[0], tt.Texts())
	}

	// Pasting files from Finder attaches them instead of pasting their names.
	f1 := filepath.Join(dir, "spec.md")
	fileData, err := transfer.FileData(f1)
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(fileData)
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if len(m.attached["s-claude"]) != 2 || m.attached["s-claude"][1] != f1 {
		t.Fatalf("pasted files attached = %v", m.attached["s-claude"])
	}

	// Pasting plain text (even alongside an image preview) pastes text normally.
	rich := transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte("hello paste")),
		transfer.Bytes(transfer.PNG, rawPNG),
	))
	tt.SetClipboardData(rich)
	tt.Key(ui.Cmd, ui.KeyV)
	tt.Frame()
	if *m.draft("s-claude") != "hello paste" || len(m.attached["s-claude"]) != 2 {
		t.Fatalf("rich text paste: draft=%q attached=%v", *m.draft("s-claude"), m.attached["s-claude"])
	}
}

func TestPastingImageRunsOffTheMainThread(t *testing.T) {
	m := NewModel(newFakeCore())
	var jobs, posted []func()
	m.background = func(f func()) { jobs = append(jobs, f) }
	m.post = func(f func()) { posted = append(posted, f) }
	m.savePaste = func([]byte) (string, error) { return "/tmp/pasted.png", nil }
	tt := newTester(t, m)

	if err := tt.Click(locales.ComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, []byte("\x89PNG")))))
	tt.Key(ui.Cmd, ui.KeyV)
	if len(jobs) != 1 || len(m.attached["s-claude"]) != 0 {
		t.Fatalf("expected save to run in background: jobs=%d attached=%v", len(jobs), m.attached["s-claude"])
	}
	jobs[0]()
	posted[0]()
	if !slices.Equal(m.attached["s-claude"], []string{"/tmp/pasted.png"}) {
		t.Fatalf("attached = %v", m.attached["s-claude"])
	}
}
