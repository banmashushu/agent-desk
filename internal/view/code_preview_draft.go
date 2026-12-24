package view

import (
	"strings"

	"github.com/egoist/mygo/ui/editor"
	"github.com/lobehub/lobe-mygo/pkg/feedback"

	"agent-desk/locales"
)

const maxCodePreviewDrafts = 16

// codePreviewDraft is text edited in the preview and not saved. The
// preview closes on Escape, the close button, a click outside, or another
// file opening; keeping the edits here means none of those throws them away.
type codePreviewDraft struct {
	text string // the edited text, as saving would write it
	base string // the file's text when the edits started
	seq  uint64
}

// bufferText returns the text as saving writes it, each line with its own
// line ending.
func bufferText(buf *editor.Buffer) string {
	var out strings.Builder
	if _, err := buf.WriteTo(&out); err != nil {
		return buf.String()
	}
	return out.String()
}

// keepCodePreviewDraft notes the preview's unsaved edits under its file,
// or forgets the file's draft once nothing is left unsaved. It reports
// whether a draft was kept.
func (m *Model) keepCodePreviewDraft() bool {
	st := &m.codePreview
	if st.buf == nil || st.fullPath == "" {
		return false
	}
	if !st.buf.Modified() {
		delete(m.codePreviewDrafts, st.fullPath)
		return false
	}
	if m.codePreviewDrafts == nil {
		m.codePreviewDrafts = map[string]codePreviewDraft{}
	}
	if _, exists := m.codePreviewDrafts[st.fullPath]; !exists {
		for len(m.codePreviewDrafts) >= maxCodePreviewDrafts {
			var oldestPath string
			var oldestSeq uint64
			first := true
			for p, d := range m.codePreviewDrafts {
				if p == st.fullPath {
					continue
				}
				if first || d.seq < oldestSeq {
					oldestPath = p
					oldestSeq = d.seq
					first = false
				}
			}
			if first {
				break
			}
			delete(m.codePreviewDrafts, oldestPath)
		}
	}
	m.codePreviewDraftSeq++
	m.codePreviewDrafts[st.fullPath] = codePreviewDraft{
		text: bufferText(st.buf),
		base: st.base,
		seq:  m.codePreviewDraftSeq,
	}
	return true
}

// codePreviewClosed keeps unsaved edits as the preview closes, says so, and
// releases decoded images and parsed preview caches while preserving display
// preferences for the next file opened.
func (m *Model) codePreviewClosed() {
	if m.keepCodePreviewDraft() {
		m.toast(feedback.ToastProps{Title: locales.CodePreviewDraftKept(), Type: feedback.ToastInfo})
	}
	m.codePreview = codePreviewState{
		wrap:               m.codePreview.wrap,
		box:                m.codePreview.box,
		splitPct:           m.codePreview.splitPct,
		visualBg:           m.codePreview.visualBg,
		mdOutlineOpen:      m.codePreview.mdOutlineOpen,
		mdActiveHeadingIdx: -1,
	}
}

// restoreCodePreviewDraft puts the file's unsaved edits back into a preview
// just loaded, in edit mode. Set is one edit, so Undo goes back to the
// file's text. When the file changed on disk since, the edits still come
// back with a warning, and keep their old base so saving asks first.
func (m *Model) restoreCodePreviewDraft(st *codePreviewState) {
	d, ok := m.codePreviewDrafts[st.fullPath]
	if !ok || st.buf == nil || st.ed == nil {
		return
	}
	if d.text == st.raw {
		// The file already holds the edits, as after saving them elsewhere.
		delete(m.codePreviewDrafts, st.fullPath)
		return
	}
	st.buf.Set(d.text)
	st.base = d.base
	st.editing = true
	st.ed.ReadOnly = false
	if st.mode == previewModeRendered {
		if st.supportsSplit() {
			st.setMode(previewModeSplit)
		} else {
			st.setMode(previewModeSource)
		}
	}
	if d.base != st.raw {
		m.toast(feedback.ToastProps{Title: locales.CodePreviewDraftStale(), Type: feedback.ToastWarning})
	}
}
