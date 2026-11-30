package view

import (
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
)

// Dialogs are built every frame, open or not: a dialog plays its way out
// in the frames after it closes, and keeps its place among the others, so
// none takes another's state.

// linger is what a dialog shows: current while it is open, and once it
// closes, what it last showed, so it plays out with it after the file,
// card or agent it was about is gone.
func linger[T any](m *Model, key string, current T, open bool) T {
	if m.lingered == nil {
		m.lingered = map[string]any{}
	}
	if open {
		m.lingered[key] = current
		return current
	}
	if last, ok := m.lingered[key].(T); ok {
		return last
	}
	return current
}

// closedDialog closes a dialog that has nothing to show any more, as when
// its session went away, keeping its place.
func closedDialog(c *ui.Context, open *bool) {
	*open = false
	feedback.Modal(c, open, feedback.ModalProps{NoFooter: true}, func() {})
}
