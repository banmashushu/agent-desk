package view

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/locales"
)

// stashedDraft is a new-session draft kept aside: its form (folder, agent,
// model, permission, plan mode, worktree) and its composer content.
type stashedDraft struct {
	form    newSessionForm
	content handedDraft
}

func (d handedDraft) empty() bool {
	return strings.TrimSpace(d.text) == "" && len(d.pastes) == 0 && len(d.files) == 0
}

// stashLinkDraft keeps aside a draft for an external link: in dir, or the
// open draft's folder when the link names none, with prompt in its
// composer. The open draft is left as it is.
func (m *Model) stashLinkDraft(dir, prompt string) {
	if dir == "" && strings.TrimSpace(prompt) == "" {
		return // a bare link brings nothing to keep
	}
	if dir == "" {
		dir = strings.TrimSpace(m.newSession.cwd)
	}
	for _, d := range m.draftStash {
		if d.form.cwd == dir && d.content.text == prompt && len(d.content.files) == 0 && len(d.content.pastes) == 0 {
			return // that link's draft waits already
		}
	}
	// The link's draft takes its folder's defaults, as a new draft there
	// would; the open one's form is put back untouched.
	cur := m.newSession
	m.newSession = newSessionForm{open: true, cwd: dir, prevSelected: cur.prevSelected, linkPrompt: prompt}
	m.applyDraftDefaults(dir)
	form := m.newSession
	m.newSession = cur
	m.draftStash = append(m.draftStash, stashedDraft{form: form, content: handedDraft{text: prompt}})
}

// switchDraft makes the draft kept aside at i the open one, and keeps the
// open one aside in its place, unless it holds nothing.
func (m *Model) switchDraft(i int) {
	if i < 0 || i >= len(m.draftStash) || m.newSession.creating {
		return
	}
	target := m.draftStash[i]
	rest := slices.Delete(slices.Clone(m.draftStash), i, i+1)
	if m.newSession.open {
		cur := stashedDraft{form: m.newSession, content: m.takeDraft(draftSessionID)}
		cur.form.problem, cur.form.folderMenuOpen = "", false
		if !cur.content.empty() {
			rest = append(rest, cur)
		}
	}
	m.draftStash = rest
	prev := m.newSession.prevSelected
	if !m.newSession.open && !isDraftSession(m.selected) {
		prev = m.selected
	}
	m.newSession = target.form
	m.newSession.open, m.newSession.prevSelected = true, prev
	m.putDraft(draftSessionID, target.content)
	m.selected = draftSessionID
	m.showSession()
	m.focusComposer = true
	if m.onSelect != nil {
		m.onSelect(m.draftSnapshot(), true)
	}
}

// discardStashedDraft drops the draft kept aside at i, as the user asked.
func (m *Model) discardStashedDraft(i int) {
	if i < 0 || i >= len(m.draftStash) {
		return
	}
	m.draftStash = slices.Delete(slices.Clone(m.draftStash), i, i+1)
}

// draftStashRows shows the drafts kept aside, each to switch to or drop.
func (m *Model) draftStashRows(c *ui.Context, tk *theme.Tokens) {
	for i, d := range m.draftStash {
		folder := filepath.Base(d.form.cwd)
		if env, ok := m.environmentFor(d.form.cwd); ok {
			folder = env.DisplayName()
		}
		preview, _, _ := userMessagePreview(d.content.text)
		ui.Row(c).Gap(8).Padding(6, 12).Radius(tk.BorderRadius).Background(tk.FillQuaternary).
			AlignItems(ui.Center).MaxWidth(520).Children(func() {
			ui.Text(c, locales.DraftStashed(folder, preview)).FontSize(12).TextColor(tk.TextSecondary).MaxLines(2).Grow(1).MinWidth(0)
			sw := ui.ButtonBase(c.Key(menuKey{"stash-switch:" + strconv.Itoa(i), draftSessionID})).Label(locales.DraftStashSwitch()).
				Padding(2, 8).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Disabled(m.newSession.creating).Shrink(0)
			sw.Children(func() { ui.Text(c, locales.DraftStashSwitch()).FontSize(12).TextColor(tk.Primary) })
			if sw.Clicked() {
				m.switchDraft(i)
			}
			drop := ui.ButtonBase(c.Key(menuKey{"stash-drop:" + strconv.Itoa(i), draftSessionID})).Label(locales.DraftStashDiscard()).
				Padding(2, 8).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer).Shrink(0)
			drop.Children(func() { ui.Text(c, locales.DraftStashDiscard()).FontSize(12).TextColor(tk.TextTertiary) })
			if drop.Clicked() {
				m.discardStashedDraft(i)
			}
		})
	}
}
