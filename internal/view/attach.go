package view

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/locales"
)

// attach adds files to a session's next message: absolute paths only,
// each once, and no more than a message takes.
func (m *Model) attach(id string, paths []string) {
	next := slices.Clone(m.attached[id])
	over := false
	for _, p := range paths {
		if !filepath.IsAbs(p) || slices.Contains(next, p) {
			continue
		}
		if len(next) >= app.MaxAttachments {
			over = true
			continue
		}
		next = append(next, p)
	}
	m.attached[id] = next
	if over {
		m.toast(feedback.ToastProps{Title: locales.AttachTooMany(strconv.Itoa(app.MaxAttachments)), Type: feedback.ToastWarning})
	}
}

// AttachDroppedFiles attaches files dropped onto the main window from Finder
// directly to the currently selected session's composer.
func (m *Model) AttachDroppedFiles(paths []string) int {
	s, ok := m.Selected()
	if !ok || len(paths) == 0 {
		return 0
	}
	var valid []string
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			valid = append(valid, p)
		}
	}
	if len(valid) == 0 {
		return 0
	}
	before := len(m.attached[s.ID])
	m.attach(s.ID, valid)
	added := len(m.attached[s.ID]) - before
	if added > 0 {
		m.showSession()
		m.focusComposer = true
		m.toast(feedback.ToastProps{
			Title: locales.FileDropAttached(strconv.Itoa(added)),
			Type:  feedback.ToastSuccess,
		})
	}
	return added
}

// takeDroppedFiles attaches files dropped on the session's card to its
// next message, and marks the card while files are dragged over it.
func (m *Model) takeDroppedFiles(card ui.Element, tk *theme.Tokens) {
	s, ok := m.Selected()
	m.fileOver = false
	if !ok {
		return
	}
	if paths := card.DroppedFiles(); paths != nil {
		m.attach(s.ID, paths)
	}
	if card.FileDragOver() {
		m.fileOver = true
		card.Border(1, tk.Primary)
	}
}

// detach takes a file off a session's next message.
func (m *Model) detach(id, path string) {
	m.attached[id] = slices.DeleteFunc(slices.Clone(m.attached[id]), func(p string) bool { return p == path })
}

// canSend reports whether the composer holds something to send.
func (m *Model) canSend(id string) bool {
	if isDraftSession(id) && m.newSession.creating {
		return false
	}
	return strings.TrimSpace(*m.draft(id)) != "" || len(m.attached[id]) > 0 || len(m.pastedBlocks[id]) > 0
}

// attachButton picks files to attach with the system's picker, off the
// main thread.
func (m *Model) attachButton(c *ui.Context, id string) {
	if !action.ActionIcon(c, lucide.Paperclip(), small(locales.AttachFiles())).Label(locales.AttachFiles()).Clicked() {
		return
	}
	m.openFilePicker(id)
}

func (m *Model) openFilePicker(id string) {
	pick, post := m.pickFiles, m.post
	done := func(paths []string, err error) {
		if err != nil {
			slog.Warn("picking files failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.AttachPickFailed(), Type: feedback.ToastError})
			return
		}
		m.attach(id, paths)
	}
	if post == nil {
		done(pick())
		return
	}
	m.background(func() {
		paths, err := pick()
		post(func() { done(paths, err) })
	})
}

// pickFilesDialog shows the system's picker for files; nil when canceled.
func pickFilesDialog() ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:   activeDialogParent(),
		Title:    locales.AttachFiles(),
		Multiple: true,
	})
}

// attachedChips show the files and collapsed large-text pastes of the next
// message. Real image files render as crisp thumbnails with click-to-preview.
func (m *Model) attachedChips(c *ui.Context, tk *theme.Tokens, id string) {
	files := m.attached[id]
	pastes := m.pastedBlocks[id]
	if len(files) == 0 && len(pastes) == 0 && !m.fileOver {
		return
	}
	ui.Row(c).Wrap().Gap(6).Padding(8, 10, 0, 10).AlignItems(ui.Center).Children(func() {
		if m.fileOver {
			ui.Text(c, locales.AttachDrop()).FontSize(12).TextColor(tk.Primary).Padding(2, 4)
		}
		for _, pb := range pastes {
			block := pb
			lbl := locales.PasteChipLabel(strconv.Itoa(block.Lines))
			ui.Row(c.Key(itemKey(block.ID))).Gap(4).Padding(2, 2, 2, 8).Radius(tk.BorderRadiusSM).
				Background(tk.FillTertiary).Border(1, tk.BorderSecondary).AlignItems(ui.Center).Children(func() {
				openBtn := ui.ButtonBase(c).Label(lbl).Row().Gap(5).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				openBtn.Children(func() {
					ui.Icon(c, lucide.FileText()).FontSize(12).TextColor(tk.Primary).Shrink(0)
					ui.Text(c, lbl).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
				})
				if openBtn.Clicked() {
					m.openPastePreview(id, block)
				}
				if action.ActionIcon(c, lucide.X(), small(locales.AttachRemove(lbl))).Label(locales.AttachRemove(lbl)).Clicked() {
					m.removePastedBlock(id, block.ID)
				}
			})
		}
		for _, f := range files {
			name := filepath.Base(f)
			if agent.ImageType(f) != "" {
				if src, w, h, ok := m.cachedImage(f); ok {
					tw, th := fitImageSize(w, h, 72, 52)
					card := ui.Box(c.Key(itemKey(f))).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).
						Background(tk.FillTertiary).Clip().Shrink(0)
					card.Children(func() {
						// A small picture sits in a card as high as the row,
						// so that its middle opens it, clear of the corner's
						// remove button.
						thumb := ui.ButtonBase(c).Label(name).Size(max(tw, 52), max(th, 52)).Center().Cursor(ui.CursorPointer)
						thumb.Children(func() {
							ui.Image(c, src).Size(tw, th)
						})
						if thumb.Clicked() {
							m.openImagePreview(f)
						}
						rm := ui.ButtonBase(c).Label(locales.AttachRemove(name)).Absolute().Top(2).Right(2).
							Size(16, 16).Radius(8).Center().Background(ui.RGBA(0, 0, 0, 0.58)).
							TextColor(ui.RGB(255, 255, 255)).Cursor(ui.CursorPointer)
						rm.Children(func() { ui.Icon(c, lucide.X()).FontSize(10) })
						if rm.Clicked() {
							m.detach(id, f)
						}
					})
					continue
				}
			}
			ui.Row(c.Key(itemKey(f))).Gap(4).Padding(2, 2, 2, 8).Radius(tk.BorderRadiusSM).
				Background(tk.FillTertiary).AlignItems(ui.Center).Children(func() {
				fileLabel(c, tk, f)
				if action.ActionIcon(c, lucide.X(), small(locales.AttachRemove(name))).Label(locales.AttachRemove(name)).Clicked() {
					m.detach(id, f)
				}
			})
		}
	})
}

// sentFiles show the files a message carried: real image attachments render as
// crisp inline thumbnails that open a full-size lightbox on click; other files
// open in Finder.
func (m *Model) sentFiles(c *ui.Context, tk *theme.Tokens, it agent.Item) {
	ui.Row(c).Wrap().Gap(6).Justify(ui.End).MaxWidth(560).AlignItems(ui.End).Children(func() {
		for _, f := range it.Files {
			name := filepath.Base(f)
			if agent.ImageType(f) != "" {
				if src, w, h, ok := m.cachedImage(f); ok {
					tw, th := fitImageSize(w, h, 220, 156)
					btn := ui.ButtonBase(c.Key(itemKey(f))).Label(locales.ImagePreviewTitle() + " " + name).
						Size(tw, th).Radius(10).Border(1, tk.BorderSecondary).Background(tk.FillTertiary).
						Clip().Cursor(ui.CursorPointer)
					btn.Children(func() {
						ui.Image(c, src).Size(tw, th)
					})
					if btn.Clicked() {
						if btn.ClickModifiers()&ui.Super != 0 && m.reveal != nil {
							m.reveal(f)
						} else {
							m.openImagePreview(f)
						}
					}
					continue
				}
			}
			chip := ui.ButtonBase(c.Key(itemKey(f))).Label(locales.AttachReveal(name)).Row().Gap(4).Padding(4, 8).
				Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			chip.Children(func() { fileLabel(c, tk, f) })
			if chip.Clicked() {
				m.reveal(f)
			}
		}
	})
}

// fileLabel is a file's icon and name.
func fileLabel(c *ui.Context, tk *theme.Tokens, path string) {
	icon := lucide.File()
	if agent.ImageType(path) != "" {
		icon = lucide.Image()
	}
	ui.Icon(c, icon).FontSize(12).TextColor(tk.TextSecondary)
	ui.Text(c, filepath.Base(path)).FontSize(12).TextColor(tk.Text).SingleLine().MaxWidth(180)
}

// onComposerPaste intercepts Cmd+V / Ctrl+V in the composer: copied files are
// attached directly, large pasted text blocks collapse into Codex-style chips,
// and pasted images (when no plain text is pasted) are saved as private PNGs.
func (m *Model) onComposerPaste(id string, svc ui.Services, text string) bool {
	data := svc.ReadClipboardData(transfer.FileList, transfer.PNG)
	if files, err := data.Files(); err == nil && len(files) > 0 {
		m.attach(id, files)
		return true
	}
	if text != "" {
		if shouldCollapsePaste(text) {
			m.addPastedBlock(id, text)
			return true
		}
		return false
	}
	png, err := data.Read(transfer.PNG)
	if err != nil || len(png) == 0 {
		return false
	}
	m.attachPastedImage(id, slices.Clone(png))
	return true
}

func (m *Model) attachPastedImage(id string, png []byte) {
	save, post := m.savePaste, m.post
	done := func(path string, err error) {
		if err != nil {
			slog.Warn("saving a pasted image failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.AttachPasteFailed(), Type: feedback.ToastError})
			return
		}
		m.attach(id, []string{path})
	}
	if post == nil {
		done(save(png))
		return
	}
	m.background(func() {
		path, err := save(png)
		post(func() { done(path, err) })
	})
}

func pasteDir(home string) string {
	if home == "" {
		return filepath.Join(os.TempDir(), "agent-desk-pasted")
	}
	return filepath.Join(home, ".agent-desk", "pasted")
}

func savePastePNG(dir string, png []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("view: paste folder: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("view: paste folder: %w", err)
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("paste-%s-%s.png", time.Now().Format("20060102-150405"), hex.EncodeToString(b[:]))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, png, 0o600); err != nil {
		return "", fmt.Errorf("view: write pasted image: %w", err)
	}
	return path, nil
}
