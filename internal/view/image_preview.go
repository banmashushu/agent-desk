package view

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

const (
	// Thresholds for Codex-style large pasted text collapsing in the composer.
	pasteCollapseLines = 12
	pasteCollapseRunes = 1200

	// Thresholds for collapsing very long sent user messages in the transcript.
	userCollapseLines = 8
	userCollapseRunes = 520
	userPreviewLines  = 6
	userPreviewRunes  = 420

	maxPreviewImageBytes = 15 << 20
	maxCachedImages      = 64
)

type pastedBlock struct {
	ID      string
	Lines   int
	Runes   int
	Preview string
	Text    string
}

type pastePreviewState struct {
	open      bool
	sessionID string
	blockID   string
	lines     int
	text      string
}

type imagePreviewState struct {
	open bool
	path string
}

type cachedImgEntry struct {
	src    ui.ImageSource
	w, h   float32
	failed bool
}

func shouldCollapsePaste(text string) bool {
	if text == "" {
		return false
	}
	if utf8.RuneCountInString(text) >= pasteCollapseRunes {
		return true
	}
	return strings.Count(strings.TrimRight(text, "\n"), "\n")+1 >= pasteCollapseLines
}

func (m *Model) addPastedBlock(sessionID, text string) {
	if m.pastedBlocks == nil {
		m.pastedBlocks = map[string][]pastedBlock{}
	}
	m.pastedSeq++
	lines := strings.Count(strings.TrimRight(text, "\n"), "\n") + 1
	preview := strings.TrimSpace(firstLine(text))
	if r := []rune(preview); len(r) > 40 {
		preview = string(r[:40]) + "…"
	}
	m.pastedBlocks[sessionID] = append(m.pastedBlocks[sessionID], pastedBlock{
		ID:      "pb-" + strconv.Itoa(m.pastedSeq),
		Lines:   lines,
		Runes:   utf8.RuneCountInString(text),
		Preview: preview,
		Text:    text,
	})
}

func (m *Model) removePastedBlock(sessionID, blockID string) {
	blocks := m.pastedBlocks[sessionID]
	if len(blocks) == 0 {
		return
	}
	out := make([]pastedBlock, 0, len(blocks))
	for _, b := range blocks {
		if b.ID != blockID {
			out = append(out, b)
		}
	}
	if len(out) == 0 {
		delete(m.pastedBlocks, sessionID)
		return
	}
	m.pastedBlocks[sessionID] = out
}

func (m *Model) composeMessageText(sessionID, typed string) string {
	blocks := m.pastedBlocks[sessionID]
	if len(blocks) == 0 {
		return typed
	}
	var parts []string
	if t := strings.TrimSpace(typed); t != "" {
		parts = append(parts, t)
	}
	for _, b := range blocks {
		if strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// userMessagePreview collapses long sent user messages into a compact preview
// and reports total line count plus whether collapsing occurred.
func userMessagePreview(text string) (preview string, lines int, collapsed bool) {
	trimmed := strings.TrimRight(text, "\n")
	lines = strings.Count(trimmed, "\n") + 1
	runes := utf8.RuneCountInString(trimmed)
	if lines <= userCollapseLines && runes <= userCollapseRunes {
		return text, lines, false
	}
	out := trimmed
	if lines > userPreviewLines {
		at := 0
		for range userPreviewLines {
			idx := strings.IndexByte(out[at:], '\n')
			if idx < 0 {
				break
			}
			at += idx + 1
		}
		if at > 0 && at <= len(out) {
			out = strings.TrimRight(out[:at], "\n")
		}
	}
	if r := []rune(out); len(r) > userPreviewRunes {
		out = strings.TrimSpace(string(r[:userPreviewRunes]))
	}
	return out + "…", lines, true
}

func (m *Model) openPastePreview(sessionID string, b pastedBlock) {
	m.pastePreview = pastePreviewState{
		open:      true,
		sessionID: sessionID,
		blockID:   b.ID,
		lines:     b.Lines,
		text:      b.Text,
	}
}

func (m *Model) pastePreviewModal(c *ui.Context, tk *theme.Tokens) {
	if !m.pastePreview.open {
		closedDialog(c, &m.pastePreview.open)
		return
	}
	feedback.Modal(c, &m.pastePreview.open, feedback.ModalProps{
		Title:    locales.PastePreviewTitle(strconv.Itoa(m.pastePreview.lines)),
		Width:    680,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			ui.Scroll(c).MaxHeight(420).Padding(10, 12).Radius(tk.BorderRadius).
				Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
				ui.Text(c, m.pastePreview.text).Font("monospace").FontSize(12).TextColor(tk.Text).Selectable()
			})
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				if action.Button(c, locales.CopyText(), action.ButtonProps{Size: theme.Small}).Clicked() {
					c.WriteClipboard(m.pastePreview.text)
				}
				if action.Button(c, locales.QuitCancel(), action.ButtonProps{Size: theme.Small}).Clicked() {
					m.pastePreview.open = false
				}
			})
		})
	})
}

func (m *Model) cachedImage(path string) (ui.ImageSource, float32, float32, bool) {
	if path == "" {
		return nil, 0, 0, false
	}
	if m.imageCache == nil {
		m.imageCache = map[string]cachedImgEntry{}
	}
	if entry, ok := m.imageCache[path]; ok {
		if entry.failed || entry.src == nil {
			return nil, 0, 0, false
		}
		return entry.src, entry.w, entry.h, true
	}
	if len(m.imageCache) >= maxCachedImages {
		clear(m.imageCache)
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxPreviewImageBytes {
		m.imageCache[path] = cachedImgEntry{failed: true}
		return nil, 0, 0, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		m.imageCache[path] = cachedImgEntry{failed: true}
		return nil, 0, 0, false
	}
	src, err := ui.DecodeImage(data)
	if err != nil || src == nil {
		m.imageCache[path] = cachedImgEntry{failed: true}
		return nil, 0, 0, false
	}
	w, h := ui.ImageSize(src)
	m.imageCache[path] = cachedImgEntry{src: src, w: w, h: h}
	return src, w, h, true
}

func fitImageSize(w, h, maxW, maxH float32) (float32, float32) {
	if w <= 0 || h <= 0 {
		return min(maxW, 180), min(maxH, 120)
	}
	scale := float32(1)
	if w > maxW {
		scale = min(scale, maxW/w)
	}
	if h > maxH {
		scale = min(scale, maxH/h)
	}
	return max(32, w*scale), max(32, h*scale)
}

func (m *Model) openImagePreview(path string) {
	if path == "" {
		return
	}
	m.imagePreview = imagePreviewState{open: true, path: path}
}

func (m *Model) imagePreviewModal(c *ui.Context, tk *theme.Tokens) {
	if !m.imagePreview.open {
		closedDialog(c, &m.imagePreview.open)
		return
	}
	modalW, modalH := responsiveModalSize(c, 920, 680)
	maxImgW := max(modalW-48, 320)
	maxImgH := max(modalH-110, 260)

	p := m.imagePreview.path
	name := filepath.Base(p)
	src, w, h, ok := m.cachedImage(p)

	title := name
	if title == "" {
		title = locales.ImagePreviewTitle()
	}
	feedback.Modal(c, &m.imagePreview.open, feedback.ModalProps{
		Title:    title,
		Width:    modalW,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(10).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if ok && w > 0 && h > 0 {
					ui.Text(c, fmt.Sprintf("%d × %d px", int(w), int(h))).Font("monospace").FontSize(12).TextColor(tk.TextDescription)
				}
				ui.Spacer(c)
				if m.reveal != nil {
					if action.Button(c, locales.RevealFolder(), action.ButtonProps{Size: theme.Small}).Clicked() {
						m.reveal(p)
					}
				}
			})
			if ok {
				dw, dh := fitImageSize(w, h, maxImgW, maxImgH)
				ui.Row(c).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Padding(8).
					Radius(tk.BorderRadius).Background(tk.FillQuaternary).Border(1, tk.BorderSecondary).Children(func() {
					ui.Image(c, src).Size(dw, dh).Radius(tk.BorderRadiusSM)
				})
			} else {
				ui.Row(c).Padding(24).Justify(ui.Center).AlignItems(ui.Center).Gap(8).
					Radius(tk.BorderRadius).Background(tk.FillQuaternary).Children(func() {
					ui.Icon(c, lucide.ImageOff()).FontSize(18).TextColor(tk.TextDescription)
					ui.Text(c, p).Font("monospace").FontSize(12).TextColor(tk.TextDescription)
				})
			}
		})
	})
}
