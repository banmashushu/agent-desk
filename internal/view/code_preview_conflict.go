package view

import (
	"errors"
	"log/slog"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

var errPreviewBinary = errors.New("view: file is binary")

// overwriteCodePreview saves the edits over changes made outside the
// preview, once the user chose to. The path is still checked as for any save.
func (m *Model) overwriteCodePreview() bool { return m.writeCodePreview(true) }

// reloadCodePreview shows the file's text on disk in place of the edits.
// Set is one edit, so Undo brings the edits back if the user wants them.
func (m *Model) reloadCodePreview() {
	st := &m.codePreview
	if st.buf == nil {
		return
	}
	text, err := st.readDisk()
	if err != nil {
		// The question stays up: the user can still overwrite or cancel.
		slog.Warn("code preview could not reload a file", "path", st.fullPath, "error", err)
		m.toast(feedback.ToastProps{Title: locales.CodePreviewFailed(), Type: feedback.ToastError})
		return
	}
	st.buf.Set(text)
	st.buf.MarkSaved()
	st.raw, st.base, st.conflict = text, text, false
}

// readDisk reads the file's text again, with the same checks as opening it.
func (st *codePreviewState) readDisk() (string, error) {
	if err := st.checkPath(); err != nil {
		return "", err
	}
	data, _, err := readPreviewFile(st.fullPath, maxCodePreviewBytes)
	if err != nil {
		return "", err
	}
	if looksBinary(data) {
		return "", errPreviewBinary
	}
	return string(data), nil
}

// codePreviewConflictBar asks what to do when a save found the file changed
// on disk since the edits started. It sits in the preview, as the Git
// panel's warnings do, so the edits stay in sight while the user chooses.
func (m *Model) codePreviewConflictBar(c *ui.Context, tk *theme.Tokens) {
	ui.Row(c).Padding(10, 12).Gap(10).AlignItems(ui.Center).Shrink(0).Radius(tk.BorderRadius).
		Background(tk.WarningBg).Border(1, tk.WarningBorder).Children(func() {
		ui.Icon(c, lucide.TriangleAlert()).FontSize(16).TextColor(tk.WarningText).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, locales.CodePreviewConflictTitle()).FontSize(13).FontWeight(600).TextColor(tk.WarningText)
			ui.Text(c, locales.CodePreviewConflictBody()).FontSize(12).TextColor(tk.TextSecondary)
		})
		chose := false
		if action.Button(c, locales.CodePreviewOverwrite(), action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Shrink(0).Clicked() {
			m.overwriteCodePreview()
			chose = true
		}
		if action.Button(c, locales.CodePreviewReload(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
			m.reloadCodePreview()
			chose = true
		}
		if action.Button(c, locales.QuitCancel(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
			m.codePreview.conflict = false
			chose = true
		}
		if chose {
			// The title's unsaved mark was drawn before the choice; draw it again.
			c.Invalidate()
		}
	})
}
