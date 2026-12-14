package view

import (
	"cmp"
	"hash/fnv"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

// projectColor holds a harmonious color tuple for identifying one project
// across the header, composer target bar, split pane, and draft-move picker.
type projectColor struct {
	dot    ui.Color
	bg     ui.Color
	border ui.Color
	text   ui.Color
}

type rgbTriple struct{ r, g, b uint8 }

// Curated 7-hue palette (indigo, violet, teal, emerald, amber, rose, sky)
// chosen for legibility on both light and dark surfaces.
var (
	projectPaletteLight = []rgbTriple{
		{59, 130, 246}, // blue
		{139, 92, 246}, // violet
		{13, 148, 136}, // teal
		{22, 163, 74},  // emerald
		{217, 119, 6},  // amber
		{225, 29, 72},  // rose
		{2, 132, 199},  // sky
	}
	projectPaletteDark = []rgbTriple{
		{96, 165, 250},  // blue
		{167, 139, 250}, // violet
		{45, 212, 191},  // teal
		{74, 222, 128},  // emerald
		{251, 191, 36},  // amber
		{251, 113, 133}, // rose
		{56, 189, 248},  // sky
	}
)

func projectAccent(tk *theme.Tokens, project string) projectColor {
	key := strings.TrimSpace(project)
	if key == "" {
		return projectColor{
			dot:    tk.TextTertiary,
			bg:     tk.FillQuaternary,
			border: tk.Border,
			text:   tk.TextSecondary,
		}
	}
	key = filepath.Clean(key)
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	idx := int(h.Sum32()) % len(projectPaletteLight)
	if tk.Dark {
		c := projectPaletteDark[idx]
		return projectColor{
			dot:    ui.RGB(c.r, c.g, c.b),
			bg:     ui.RGBA(c.r, c.g, c.b, 0.16),
			border: ui.RGBA(c.r, c.g, c.b, 0.42),
			text:   ui.RGB(c.r, c.g, c.b),
		}
	}
	c := projectPaletteLight[idx]
	return projectColor{
		dot:    ui.RGB(c.r, c.g, c.b),
		bg:     ui.RGBA(c.r, c.g, c.b, 0.11),
		border: ui.RGBA(c.r, c.g, c.b, 0.36),
		text:   ui.RGB(c.r, c.g, c.b),
	}
}

func (m *Model) sessionProjectInfo(s agent.Snapshot) (projectPath, displayName string) {
	p := projectOf(s)
	if p == "" || p == "." {
		return "", ""
	}
	return p, m.projectDisplayName(p)
}

func (m *Model) projectPill(c *ui.Context, tk *theme.Tokens, projectPath, displayName string, compact bool) {
	if displayName == "" {
		return
	}
	acc := projectAccent(tk, projectPath)
	h := float32(20)
	padX := float32(7)
	fontSize := float32(11)
	dotSize := float32(6)
	if compact {
		h = 18
		padX = 6
		fontSize = 10.5
		dotSize = 5.5
	}
	ui.Row(c).Height(h).Padding(0, padX).Gap(5).AlignItems(ui.Center).Shrink(0).
		Radius(h/2).Background(acc.bg).Border(1, acc.border).Children(func() {
		ui.Box(c).Size(dotSize, dotSize).Radius(dotSize / 2).Background(acc.dot).Shrink(0)
		ui.Text(c, displayName).FontSize(fontSize).FontWeight(600).TextColor(acc.text).SingleLine().MaxWidth(130)
	})
}

func (m *Model) composerTargetLabel(s agent.Snapshot) string {
	_, proj := m.sessionProjectInfo(s)
	title := sessionTitle(s)
	if proj != "" && title != "" && !strings.EqualFold(proj, title) {
		return proj + " · " + title
	}
	if proj != "" {
		return proj
	}
	return title
}

func (m *Model) composerBorderColor(tk *theme.Tokens, s agent.Snapshot, focused bool) ui.Color {
	if isPlanModeActive(s) {
		return tk.PrimaryBorder
	}
	projPath, _ := m.sessionProjectInfo(s)
	hasAttachments := len(m.attached[s.ID]) > 0
	hasDraft := strings.TrimSpace(*m.draft(s.ID)) != "" || len(m.pastedBlocks[s.ID]) > 0
	if projPath != "" && (hasAttachments || hasDraft || (m.splitID != "" && focused)) {
		return projectAccent(tk, projPath).border
	}
	return tk.Border
}

// composerContextBar renders a compact identity bar at the top of the composer
// showing the exact project, session title, and provider receiving the message,
// an explicit destination cue when screenshots/files are attached, and a
// one-click "Move draft" action to reroute a mistyped draft to another session.
func (m *Model) composerContextBar(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	id := s.ID
	if isDraftSession(id) {
		return
	}
	projPath, projName := m.sessionProjectInfo(s)
	title := sessionTitle(s)
	hasAttachments := len(m.attached[id]) > 0
	hasDraft := m.canSend(id)

	ui.Row(c.Key(composerKey("ctx:"+id))).FillWidth().Gap(6).Padding(0, 4).AlignItems(ui.Center).Children(func() {
		// Left: [● project] · session title · Provider
		targetTip := locales.ComposerTargetTooltip(m.composerTargetLabel(s))
		if projPath != "" {
			targetTip += " (" + projPath + ")"
		}
		ident := ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center)
		ident.Children(func() {
			titleText := "→ " + title
			if projName != "" {
				m.projectPill(c, tk, projPath, projName, true)
				titleText = "· " + title
			}
			ui.Text(c, titleText).FontSize(11).FontWeight(500).TextColor(tk.TextSecondary).SingleLine().Grow(1).MinWidth(0)
			ui.Text(c, providerName(s.Provider)).FontSize(10.5).TextColor(tk.TextTertiary).SingleLine().Shrink(0)
		})
		overlay.Tooltip(c, ident, targetTip, overlay.TooltipProps{})

		// Highlight destination explicitly whenever screenshots/files are attached.
		if hasAttachments && projName != "" {
			acc := projectAccent(tk, projPath)
			ui.Row(c).Height(19).Padding(0, 7).Gap(4).AlignItems(ui.Center).Shrink(0).
				Radius(10).Background(acc.bg).Border(1, acc.border).Children(func() {
				ui.Icon(c, lucide.Send()).FontSize(9.5).TextColor(acc.text).Shrink(0)
				ui.Text(c, locales.ComposerTargetSendingTo(projName)).FontSize(10.5).FontWeight(600).TextColor(acc.text).SingleLine()
			})
		}

		// Right: one-click "Move draft" when draft text or attachments exist and other sessions exist.
		if hasDraft && m.hasOtherSessions(id) {
			m.composerMoveDraftButton(c, tk, s)
		}
	})
}

func (m *Model) hasOtherSessions(excludeID string) bool {
	for _, s := range m.sessions {
		if s.ID != excludeID && !isDraftSession(s.ID) {
			return true
		}
	}
	return false
}

func (m *Model) moveDraftCandidates(excludeID, query string) []agent.Snapshot {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []agent.Snapshot
	for _, s := range m.sessions {
		if s.ID == excludeID || isDraftSession(s.ID) {
			continue
		}
		if q != "" {
			_, proj := m.sessionProjectInfo(s)
			hay := strings.ToLower(proj + " " + sessionTitle(s) + " " + providerName(s.Provider) + " " + s.Branch)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, s)
	}
	slices.SortStableFunc(out, func(a, b agent.Snapshot) int {
		// Prefer currently visible split partner first, then most recently active.
		aSplit := a.ID == m.splitID
		bSplit := b.ID == m.splitID
		if aSplit != bSplit {
			if aSplit {
				return -1
			}
			return 1
		}
		if d := b.UpdatedAt.Compare(a.UpdatedAt); d != 0 {
			return d
		}
		return cmp.Compare(sessionTitle(a), sessionTitle(b))
	})
	return out
}

func (m *Model) composerMoveDraftButton(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	id := s.ID
	if m.moveDraftOpen == nil {
		m.moveDraftOpen = map[string]bool{}
	}
	if m.moveDraftQuery == nil {
		m.moveDraftQuery = map[string]string{}
	}
	open := m.moveDraftOpen[id]
	trigger := ui.ButtonBase(c.Key(menuKey{"move-draft-btn", id})).Label(locales.ComposerMoveDraft()).
		Row().Gap(4).Padding(0, 7).Height(20).Radius(10).AlignItems(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	if open || trigger.Hovered() {
		trigger.Background(tk.FillTertiary)
	} else {
		trigger.Background(tk.FillQuaternary)
	}
	trigger.Children(func() {
		ui.Icon(c, lucide.ArrowRightLeft()).FontSize(10).TextColor(tk.TextSecondary).Shrink(0)
		ui.Text(c, locales.ComposerMoveDraft()).FontSize(10.5).FontWeight(500).TextColor(tk.TextSecondary).SingleLine()
	})
	overlay.Tooltip(c, trigger, locales.ComposerMoveDraftTitle(), overlay.TooltipProps{})
	overlay.Popover(c.Key(menuKey{"move-draft-pop", id}), trigger, &open, overlay.PopoverProps{Placement: overlay.Top}, func() {
		q := m.moveDraftQuery[id]
		ui.Column(c).Width(300).Gap(6).Children(func() {
			ui.Text(c, locales.ComposerMoveDraftTitle()).FontSize(11.5).FontWeight(600).TextColor(tk.Text)
			if len(m.sessions) > 5 {
				field.Input(c.Key(menuKey{"move-draft-q", id}), &q, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.ComposerMoveDraftSearch(),
				}).Label(locales.ComposerMoveDraftSearch())
				m.moveDraftQuery[id] = q
			}
			cands := m.moveDraftCandidates(id, q)
			if len(cands) == 0 {
				ui.Text(c, locales.ComposerMoveDraftEmpty()).FontSize(12).TextColor(tk.TextDescription).Padding(4, 2)
				return
			}
			ui.Scroll(c).MaxHeight(240).Gap(3).Children(func() {
				for _, cand := range cands {
					target := cand
					tProjPath, tProjName := m.sessionProjectInfo(target)
					tTitle := sessionTitle(target)
					row := ui.ButtonBase(c.Key(menuKey{"move-draft-to:" + target.ID, id})).
						Label(tProjName+" "+tTitle).FillWidth().Row().Gap(6).Padding(5, 7).
						Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if row.Hovered() {
						row.Background(tk.FillQuaternary)
					}
					row.Children(func() {
						if tProjName != "" {
							m.projectPill(c, tk, tProjPath, tProjName, true)
						}
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, tTitle).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
							ui.Text(c, providerName(target.Provider)+" · "+sessionStatus(target)).FontSize(10.5).TextColor(tk.TextDescription).SingleLine()
						})
					})
					if row.Clicked() {
						open = false
						delete(m.moveDraftQuery, id)
						if m.moveDraftToSession(id, target.ID) {
							feedback.ShowToast(c, feedback.ToastProps{
								Title: locales.ComposerMovedDraftToast(m.composerTargetLabel(target)),
								Type:  feedback.ToastSuccess,
							})
						}
					}
				}
			})
		})
	})
	m.moveDraftOpen[id] = open
	if !open {
		delete(m.moveDraftQuery, id)
	}
}

// moveDraftToSession moves the text draft, collapsed pasted blocks, and
// attached files/screenshots from fromID into targetID, clears fromID, and
// switches focus to targetID so a mistyped message can be redirected in one click.
func (m *Model) moveDraftToSession(fromID, targetID string) bool {
	if fromID == "" || targetID == "" || fromID == targetID {
		return false
	}
	if _, ok := m.session(targetID); !ok {
		return false
	}
	srcText := *m.draft(fromID)
	srcFiles := slices.Clone(m.attached[fromID])
	srcPastes := slices.Clone(m.pastedBlocks[fromID])
	if strings.TrimSpace(srcText) == "" && len(srcFiles) == 0 && len(srcPastes) == 0 {
		return false
	}

	m.appendPayloadToSession(targetID, srcText, srcFiles, srcPastes)

	// Clear source composer cleanly.
	m.queueDraftReplace(fromID, "")
	delete(m.attached, fromID)
	delete(m.pastedBlocks, fromID)
	delete(m.undonePastes, fromID)
	delete(m.editResend, fromID)
	delete(m.moveDraftOpen, fromID)

	m.focusSessionComposer(targetID)
	return true
}

func (m *Model) appendPayloadToSession(targetID, srcText string, srcFiles []string, srcPastes []pastedBlock) {
	dstText := *m.draft(targetID)
	prefixLen := 0
	if srcText != "" {
		mergedText := srcText
		if strings.TrimSpace(dstText) != "" {
			sep := "\n\n"
			trimmed := strings.TrimRight(dstText, "\n")
			prefixLen = len(trimmed) + len(sep)
			mergedText = trimmed + sep + srcText
		}
		m.queueDraftReplace(targetID, mergedText)
	}

	if len(srcPastes) > 0 {
		if m.pastedBlocks == nil {
			m.pastedBlocks = map[string][]pastedBlock{}
		}
		dstPastes := slices.Clone(m.pastedBlocks[targetID])
		for _, b := range srcPastes {
			if b.At >= 0 {
				b.At += prefixLen
			}
			b.before, b.after = "", ""
			dstPastes = append(dstPastes, b)
		}
		m.pastedBlocks[targetID] = dstPastes
	}

	if len(srcFiles) > 0 {
		if m.attached == nil {
			m.attached = map[string][]string{}
		}
		dstFiles := slices.Clone(m.attached[targetID])
		for _, f := range srcFiles {
			if !slices.Contains(dstFiles, f) {
				dstFiles = append(dstFiles, f)
			}
		}
		m.attached[targetID] = dstFiles
	}
}

func (m *Model) focusSessionComposer(targetID string) {
	if targetID == m.splitID {
		m.splitFocusRight = true
		m.focusSplitComposer = true
	} else {
		m.splitFocusRight = false
		m.OpenSession(targetID)
		m.focusComposer = true
	}
}

func isLatestUserItem(s agent.Snapshot, itemID string) bool {
	if itemID == "" {
		return false
	}
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemUser {
			return s.Items[i].ID == itemID
		}
	}
	return false
}

// userMessageForwardButton renders a hover action on a sent user message to
// retract (interrupting an active mis-triggered turn) and move its text and
// attachments into another session's composer.
func (m *Model) userMessageForwardButton(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, it agent.Item, key string) {
	if (it.Text == "" && len(it.Files) == 0) || !m.hasOtherSessions(s.ID) {
		return
	}
	if m.forwardMsgOpen == nil {
		m.forwardMsgOpen = map[string]bool{}
	}
	if m.forwardMsgQuery == nil {
		m.forwardMsgQuery = map[string]string{}
	}
	retracting := s.Status.Busy() && isLatestUserItem(s, it.ID)
	btnTip := locales.MsgForward()
	popTitle := locales.MsgForwardTitle()
	if retracting {
		btnTip = locales.MsgRetractForward()
		popTitle = locales.MsgRetractForwardTitle()
	}
	open := m.forwardMsgOpen[key]
	trigger := action.ActionIcon(c.Key(menuKey{"fwd-btn", key}), lucide.ArrowRightLeft(), small(btnTip)).
		Label(btnTip + " " + it.ID)
	overlay.Popover(c.Key(menuKey{"fwd-pop", key}), trigger, &open, overlay.PopoverProps{Placement: overlay.Bottom}, func() {
		q := m.forwardMsgQuery[key]
		ui.Column(c).Width(300).Gap(6).Children(func() {
			ui.Text(c, popTitle).FontSize(11.5).FontWeight(600).TextColor(tk.Text)
			if len(m.sessions) > 5 {
				field.Input(c.Key(menuKey{"fwd-q", key}), &q, field.InputProps{
					Size:        theme.Small,
					Placeholder: locales.ComposerMoveDraftSearch(),
				}).Label(locales.ComposerMoveDraftSearch())
				m.forwardMsgQuery[key] = q
			}
			cands := m.moveDraftCandidates(s.ID, q)
			if len(cands) == 0 {
				ui.Text(c, locales.ComposerMoveDraftEmpty()).FontSize(12).TextColor(tk.TextDescription).Padding(4, 2)
				return
			}
			ui.Scroll(c).MaxHeight(240).Gap(3).Children(func() {
				for _, cand := range cands {
					target := cand
					tProjPath, tProjName := m.sessionProjectInfo(target)
					tTitle := sessionTitle(target)
					row := ui.ButtonBase(c.Key(menuKey{"fwd-to:" + target.ID, key})).
						Label(tProjName+" "+tTitle).FillWidth().Row().Gap(6).Padding(5, 7).
						Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if row.Hovered() {
						row.Background(tk.FillQuaternary)
					}
					row.Children(func() {
						if tProjName != "" {
							m.projectPill(c, tk, tProjPath, tProjName, true)
						}
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, tTitle).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
							ui.Text(c, providerName(target.Provider)+" · "+sessionStatus(target)).FontSize(10.5).TextColor(tk.TextDescription).SingleLine()
						})
					})
					if row.Clicked() {
						open = false
						delete(m.forwardMsgQuery, key)
						interrupted, ok := m.retractAndForwardMessage(s, it, target.ID)
						if ok {
							toastTitle := locales.MsgForwardedToast(m.composerTargetLabel(target))
							if interrupted {
								toastTitle = locales.MsgRetractedMovedToast(m.composerTargetLabel(target))
							}
							feedback.ShowToast(c, feedback.ToastProps{
								Title: toastTitle,
								Type:  feedback.ToastSuccess,
							})
						}
					}
				}
			})
		})
	})
	m.forwardMsgOpen[key] = open
	if !open {
		delete(m.forwardMsgQuery, key)
	}
}

// retractAndForwardMessage copies a sent user message (text and attached files)
// into targetID's composer, interrupts s when it is still actively running the
// mistakenly sent latest turn, and focuses targetID.
func (m *Model) retractAndForwardMessage(s agent.Snapshot, it agent.Item, targetID string) (interrupted, ok bool) {
	if s.ID == "" || targetID == "" || s.ID == targetID {
		return false, false
	}
	if _, exists := m.session(targetID); !exists {
		return false, false
	}
	if strings.TrimSpace(it.Text) == "" && len(it.Files) == 0 {
		return false, false
	}
	if s.Status.Busy() && isLatestUserItem(s, it.ID) {
		if err := m.core.Interrupt(s.ID); err != nil {
			slog.Warn("interrupting session during retract-and-forward failed", "session", s.ID, "error", err)
		} else {
			interrupted = true
		}
	}
	m.appendPayloadToSession(targetID, it.Text, it.Files, nil)
	m.focusSessionComposer(targetID)
	return interrupted, true
}
