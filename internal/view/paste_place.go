package view

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

// placePastes puts the pastes the composer took since the last frame where
// they were pasted: in place of the selection, which goes as a paste
// replacing it would, at the caret otherwise. bound is the input's value
// and text the session's draft, both left holding the edited text.
func (m *Model) placePastes(id string, area ui.Element, bound, text *string) {
	blocks := m.pastedBlocks[id]
	if !slices.ContainsFunc(blocks, func(b pastedBlock) bool { return b.At < 0 }) {
		return
	}
	start, end := area.TextSelection()
	before := *bound
	if start != end {
		area.ReplaceText(start, end, "")
		m.shiftPastes(id, *text, *bound)
		*text = *bound
		m.composerLast[id] = *bound
		blocks = m.pastedBlocks[id]
	}
	placed := slices.Clone(blocks)
	for i := range placed {
		if placed[i].At < 0 {
			placed[i].At = start
			if before != *bound {
				placed[i].before, placed[i].after = before, *bound
			}
		}
	}
	m.pastedBlocks[id] = placed
	// A new edit: what an undo took back can't be redone any more.
	delete(m.undonePastes, id)
}

// historyEdit is an undo or a redo of the composer's text.
type historyEdit int

const (
	ordinaryEdit historyEdit = iota
	undoEdit
	redoEdit
)

// observeHistory notes an Undo or Redo of session id's composer, by its
// keys or the Edit menu, so that the change of text it brings is taken
// for it and not for typing.
func (m *Model) observeHistory(id string, ev ui.InputEvent) {
	h := ordinaryEdit
	switch {
	case ev.Kind == ui.InputCommand && ev.Text == "undo":
		h = undoEdit
	case ev.Kind == ui.InputCommand && ev.Text == "redo":
		h = redoEdit
	case ev.Kind == ui.InputKeyDown && ev.Mods == ui.Cmd && ev.Key == ui.KeyZ:
		h = undoEdit
	case ev.Kind == ui.InputKeyDown && (ev.Mods == ui.Cmd|ui.Shift && ev.Key == ui.KeyZ || ev.Mods == ui.Cmd && ev.Key == ui.KeyY):
		h = redoEdit
	default:
		return
	}
	if m.historyEdits == nil {
		m.historyEdits = map[string]historyEdit{}
	}
	m.historyEdits[id] = h
}

// followPasteEdit keeps session id's pastes in step with the user's edit of
// the composer's text from old to next. Only an Undo or a Redo moves a
// paste through the history: the undo of the edit a paste made, from the
// text it left back to the text it found, takes the paste back, and its
// redo brings it again. Any other edit moves the pastes with the text
// around them and ends what a redo could bring back.
func (m *Model) followPasteEdit(id, old, next string) {
	h := m.historyEdits[id]
	delete(m.historyEdits, id)
	blocks := m.pastedBlocks[id]
	switch h {
	case undoEdit:
		for i := len(blocks) - 1; i >= 0; i-- {
			if b := blocks[i]; b.after != b.before && b.after == old && b.before == next {
				if m.undonePastes == nil {
					m.undonePastes = map[string][]pastedBlock{}
				}
				m.undonePastes[id] = append(m.undonePastes[id], b)
				m.removePastedBlock(id, b.ID)
				return
			}
		}
	case redoEdit:
		if undone := m.undonePastes[id]; len(undone) > 0 {
			if b := undone[len(undone)-1]; b.before == old && b.after == next {
				m.undonePastes[id] = undone[:len(undone)-1]
				m.pastedBlocks[id] = append(slices.Clone(blocks), b)
				return
			}
		}
	default:
		delete(m.undonePastes, id)
	}
	m.shiftPastes(id, old, next)
}

// dropPastes clears session id's pastes and what an undo took back of them.
func (m *Model) dropPastes(id string) {
	delete(m.pastedBlocks, id)
	delete(m.undonePastes, id)
	delete(m.historyEdits, id)
}

// shiftPastes keeps session id's placed pastes where they were in the text
// as it changes from old to next: those after the edit move with the text
// after it, those within text taken out go to where it was. Text typed at
// a paste's place goes after the paste, as the caret is after it once
// pasted.
func (m *Model) shiftPastes(id, old, next string) {
	blocks := m.pastedBlocks[id]
	if len(blocks) == 0 || old == next {
		return
	}
	o, n := []rune(old), []rune(next)
	pre := 0
	for pre < len(o) && pre < len(n) && o[pre] == n[pre] {
		pre++
	}
	suf := 0
	for suf < len(o)-pre && suf < len(n)-pre && o[len(o)-1-suf] == n[len(n)-1-suf] {
		suf++
	}
	shifted := slices.Clone(blocks)
	for i, b := range shifted {
		switch {
		case b.At <= pre:
		case b.At >= len(o)-suf:
			shifted[i].At = b.At + len(n) - len(o)
		default:
			shifted[i].At = pre
		}
	}
	m.pastedBlocks[id] = shifted
}

// composeMessageText is the message session id's draft text typed makes
// with its pastes, each where it was pasted, set off from the text around
// it by a blank line.
func (m *Model) composeMessageText(sessionID, typed string) string {
	blocks := m.pastedBlocks[sessionID]
	if len(blocks) == 0 {
		return typed
	}
	runes := []rune(typed)
	at := func(b pastedBlock) int {
		if b.At < 0 || b.At > len(runes) {
			return len(runes)
		}
		return b.At
	}
	ordered := slices.Clone(blocks)
	slices.SortStableFunc(ordered, func(a, b pastedBlock) int { return cmp.Compare(at(a), at(b)) })
	var parts []string
	add := func(s string) {
		if strings.TrimSpace(s) != "" {
			parts = append(parts, s)
		}
	}
	prev := 0
	for _, b := range ordered {
		add(strings.TrimSpace(string(runes[prev:at(b)])))
		add(strings.Trim(b.Text, "\r\n"))
		prev = at(b)
	}
	add(strings.TrimSpace(string(runes[prev:])))
	return strings.Join(parts, "\n\n")
}

// draftEmpty reports whether session id's composer holds no text to send,
// typed or pasted.
func (m *Model) draftEmpty(id string) bool {
	return strings.TrimSpace(*m.draft(id)) == "" && len(m.pastedBlocks[id]) == 0
}
