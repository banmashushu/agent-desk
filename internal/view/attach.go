package view

import (
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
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
	return strings.TrimSpace(*m.draft(id)) != "" || len(m.attached[id]) > 0
}

// attachButton picks files to attach with the system's picker, off the
// main thread.
func (m *Model) attachButton(c *ui.Context, id string) {
	if !action.ActionIcon(c, lucide.Paperclip(), small(locales.AttachFiles())).Label(locales.AttachFiles()).Clicked() {
		return
	}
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
	return mygo.Dialog.Open(mygo.OpenDialogOptions{Title: locales.AttachFiles(), Multiple: true})
}

// attachedChips show the files of the next message, each with a button
// that takes it off.
func (m *Model) attachedChips(c *ui.Context, tk *theme.Tokens, id string) {
	files := m.attached[id]
	if len(files) == 0 && !m.fileOver {
		return
	}
	ui.Row(c).Wrap().Gap(6).Padding(8, 10, 0, 10).Children(func() {
		if m.fileOver {
			ui.Text(c, locales.AttachDrop()).FontSize(12).TextColor(tk.Primary).Padding(2, 4)
		}
		for _, f := range files {
			ui.Row(c.Key(itemKey(f))).Gap(4).Padding(2, 2, 2, 8).Radius(tk.BorderRadiusSM).
				Background(tk.FillTertiary).AlignItems(ui.Center).Children(func() {
				fileLabel(c, tk, f)
				name := filepath.Base(f)
				if action.ActionIcon(c, lucide.X(), small(locales.AttachRemove(name))).Label(locales.AttachRemove(name)).Clicked() {
					m.detach(id, f)
				}
			})
		}
	})
}

// sentFiles show the files a message carried; a click shows one in the
// Finder.
func (m *Model) sentFiles(c *ui.Context, tk *theme.Tokens, it agent.Item) {
	ui.Row(c).Wrap().Gap(6).Justify(ui.End).MaxWidth(560).Children(func() {
		for _, f := range it.Files {
			name := filepath.Base(f)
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
