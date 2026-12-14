package view

import (
	"errors"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

var stopGlyph = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 12 12"><rect width="12" height="12" rx="2.5" fill="currentColor"/></svg>`))

var fastBoltFilled = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="currentColor" d="M13 2 3 14h8l-1 8 10-12h-8l1-8z"/></svg>`))

// composer is the message box of session s: Enter sends, Shift+Enter
// starts a new line. Each session has its own text and undo history. While
// the agent works, a stop button ends its turn; sending then adds to it.
func (m *Model) composer(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	m.composerInto(c, tk, s, &m.composerInput, true)
}

func (m *Model) boundDraft(id string) *string {
	if m.composerBound == nil {
		m.composerBound = map[string]*string{}
	}
	p, ok := m.composerBound[id]
	if !ok {
		cur := *m.draft(id)
		p = &cur
		m.composerBound[id] = p
		if m.composerLast == nil {
			m.composerLast = map[string]string{}
		}
		m.composerLast[id] = cur
	}
	return p
}

func (m *Model) queueDraftReplace(id, next string) {
	*m.draft(id) = next
	if m.pendingDraft == nil {
		m.pendingDraft = map[string]string{}
	}
	m.pendingDraft[id] = next
}

func (m *Model) composerInto(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, handle *ui.Handle, primary bool) {
	id := s.ID
	focused := handle.Focused(c)
	if m.splitID != "" && focused {
		m.splitFocusRight = !primary
	}
	edge := m.composerBorderColor(tk, s, focused)
	text := m.draft(id)
	bound := m.boundDraft(id)
	ui.Column(c.Key(sessionKey(id))).Radius(16).Border(1, edge).Background(tk.BgElevated).
		Padding(8, 12, 8, 12).Gap(6).
		Shadow(0, 2, 6, 0, ui.RGBA(15, 23, 42, 0.045)).Shadow(0, 10, 28, 0, ui.RGBA(15, 23, 42, 0.06)).
		Children(func() {
			draftMode := isDraftSession(id)
			a11yLabel := locales.ComposerPlaceholder()
			placeholder := a11yLabel
			if draftMode {
				a11yLabel = locales.DraftPlaceholder(providerName(s.Provider))
				placeholder = a11yLabel
			} else if tgt := m.composerTargetLabel(s); tgt != "" {
				placeholder = locales.ComposerPlaceholderTarget(tgt)
			}
			ghostSug := ""
			if primary && !draftMode && *text == "" && *bound == "" {
				ghostSug = m.activeSuggestion(s)
			}
			m.composerContextBar(c, tk, s)
			m.attachedChips(c, tk, id)
			m.planModeChip(c, tk, s)
			m.editResendChip(c, tk, s)
			m.targetChips(c, tk, id)
			if ghostSug != "" {
				m.composerSuggestionBar(c, tk, s, ghostSug)
			}

			svc := c.Services()
			renderTextArea := func() {
				area := ui.TextAreaBase(c, bound).Lines(1, 10).FocusRing(false).
					Placeholder(placeholder).PlaceholderColor(tk.TextPlaceholder).
					Bind(handle).Label(a11yLabel).Padding(0).FontSize(m.chatSize()).LineHeight(1.4).
					TextColor(tk.Text).Cursor(ui.CursorText).
					OnTextKey(func(k ui.TextKey) bool { return m.onComposerKey(id, k) }).
					OnPaste(func(pasted string) bool { return m.onComposerPaste(id, svc, pasted) })
				if m.composerLast == nil {
					m.composerLast = map[string]string{}
				}
				last := m.composerLast[id]
				if next, ok := m.pendingDraft[id]; ok {
					delete(m.pendingDraft, id)
					area.ReplaceText(0, math.MaxInt, next)
					*bound = next
					*text = next
					m.composerLast[id] = next
				} else if *bound != last {
					// The user's edit: an undo or redo of a paste
					// takes it back or brings it again; pastes keep
					// their place in the text around them.
					m.followPasteEdit(id, last, *bound)
					*text = *bound
					m.composerLast[id] = *bound
				} else if *text != last {
					area.ReplaceText(0, math.MaxInt, *text)
					*bound = *text
					m.composerLast[id] = *bound
				}
				m.placePastes(id, area, bound, text)
				// An Undo or Redo that changed nothing is over.
				delete(m.historyEdits, id)
				if primary && m.focusComposer {
					m.focusComposer = false
					handle.Focus(c)
				} else if !primary && m.focusSplitComposer {
					m.focusSplitComposer = false
					handle.Focus(c)
				}
			}

			if draftMode {
				// Integrated draft composer: spacious full-width input above a
				// single unified control strip with inline Agent + Worktree selectors.
				ui.Column(c.Key(composerKey("text"))).FillWidth().MinHeight(36).
					Justify(ui.Center).Padding(4, 6, 2, 6).
					ObserveInput(func(ev ui.InputEvent) { m.observeHistory(id, ev) }).Children(renderTextArea)
				ui.Row(c.Key(composerKey("draft-bar"))).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						m.composerPlusMenu(c, tk, s, handle)
						m.composerDraftProviderBar(c, tk)
						m.composerDraftWorktreeToggle(c, tk)
					})
					ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Height(28).Margin(0, 0, 0, ui.Auto).Children(func() {
						if agent.CapabilitiesFor(s.Provider).SupportsServiceTier {
							m.composerFastToggle(c, tk, s)
						}
						m.composerSettingsMenu(c, tk, s)
						m.composerMicButton(c, tk, s)
						m.sendButton(c, tk, id)
					})
				})
				return
			}

			// Clean dual-row card composer: full-width auto-growing input above a
			// steady, non-jumping bottom toolbar (left: tools, Plan pill, pinned
			// quick prompts; right: interactive context meter, model/permission,
			// voice, schedule, stop/send).
			ui.Column(c.Key(composerKey("text"))).FillWidth().MinHeight(34).
				Justify(ui.Center).Padding(4, 6, 2, 6).
				ObserveInput(func(ev ui.InputEvent) { m.observeHistory(id, ev) }).Children(renderTextArea)

			ui.Row(c.Key(composerKey("bar"))).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
					m.composerPlusMenu(c, tk, s, handle)
					if agent.Supports(s.Provider, agent.PermissionPlan) {
						m.composerPlanPill(c, tk, s)
					}
					for _, sn := range m.pinnedQuickSnippets() {
						if compactChip(c.Key(menuKey{"pin-sn:" + sn.key, id}), tk, sn.name, false, false) {
							draft := m.draft(id)
							next := sn.text
							if strings.TrimSpace(*draft) != "" {
								next = strings.TrimRight(*draft, " \n") + "\n\n" + sn.text
							}
							m.queueDraftReplace(id, next)
							handle.Focus(c)
						}
					}
				})

				ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Height(28).Margin(0, 0, 0, ui.Auto).Children(func() {
					m.contextMeter(c, tk, s)
					if agent.CapabilitiesFor(s.Provider).SupportsServiceTier {
						m.composerFastToggle(c, tk, s)
					}
					m.composerSettingsMenu(c, tk, s)
					m.composerMicButton(c, tk, s)
					m.composerScheduleButton(c, tk, s)
					if atWork(s) {
						m.stopButton(c, tk, id)
						if m.canSend(id) {
							m.sendButton(c, tk, id)
						}
					} else {
						m.sendButton(c, tk, id)
					}
				})
			})
		})
}

func (m *Model) composerPlanPill(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	on := isPlanModeActive(s)
	btn := ui.ButtonBase(c.Key(menuKey{"plan-pill", s.ID})).Label(locales.PlanModeLabel()+" (Shift+Tab)").
		Row().Gap(4).Padding(0, 8).Height(24).Radius(12).AlignItems(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	if on {
		btn.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
	} else if btn.Hovered() {
		btn.Background(tk.FillQuaternary)
	}
	btn.Children(func() {
		iconCol := tk.TextTertiary
		txtCol := tk.TextSecondary
		if on {
			iconCol = tk.Primary
			txtCol = tk.PrimaryText
		}
		ui.Icon(c, lucide.ClipboardList()).FontSize(12).TextColor(iconCol).Shrink(0)
		t := ui.Text(c, locales.PlanModeLabel()).FontSize(11).TextColor(txtCol).SingleLine()
		if on {
			t.FontWeight(600)
		}
	})
	overlay.Tooltip(c, btn, locales.PlanModeDesc()+" (Shift+Tab)", overlay.TooltipProps{})
	if btn.Clicked() {
		m.togglePlanMode(c, s)
	}
}

func (m *Model) togglePlanMode(c *ui.Context, s agent.Snapshot) {
	planOn := isPlanModeActive(s)
	if !planOn && m.refuseUnsupported(s.Provider, agent.PermissionPlan) {
		return
	}
	if isDraftSession(s.ID) {
		m.newSession.planMode = !planOn
		msg := locales.PlanModeOn()
		if planOn {
			msg = locales.PlanModeOff()
		}
		if c != nil {
			feedback.ShowToast(c, feedback.ToastProps{Title: msg, Type: feedback.ToastInfo})
		} else {
			m.toast(feedback.ToastProps{Title: msg, Type: feedback.ToastInfo})
		}
		return
	}
	if err := m.core.SetPlanMode(s.ID, !planOn); err != nil {
		slog.Warn("toggling plan mode failed", "error", err)
		tp := feedback.ToastProps{Title: locales.PermissionFailed(), Description: permissionProblem(err), Type: feedback.ToastError}
		if c != nil {
			feedback.ShowToast(c, tp)
		} else {
			m.toast(tp)
		}
		return
	}
	msg := locales.PlanModeOn()
	if planOn {
		msg = locales.PlanModeOff()
	}
	if c != nil {
		feedback.ShowToast(c, feedback.ToastProps{Title: msg, Type: feedback.ToastInfo})
	} else {
		m.toast(feedback.ToastProps{Title: msg, Type: feedback.ToastInfo})
	}
	m.Refresh()
}

func (m *Model) composerPlusMenu(c *ui.Context, tk *theme.Tokens, s agent.Snapshot, handle *ui.Handle) {
	id := s.ID
	if m.plusOpen == nil {
		m.plusOpen = map[string]bool{}
	}
	open := m.plusOpen[id]
	trigger := ui.ButtonBase(c.Key(menuKey{"plus-btn", id})).Label(locales.ComposerMoreTools()).
		Size(28, 28).Radius(14).Center().Shrink(0).Cursor(ui.CursorPointer)
	if trigger.Hovered() || open {
		trigger.Background(tk.FillQuaternary).TextColor(tk.Text)
	} else {
		trigger.TextColor(tk.TextSecondary)
	}
	trigger.Children(func() {
		ui.Icon(c, lucide.Plus()).FontSize(14)
	})
	overlay.Tooltip(c, trigger, locales.ComposerMoreTools(), overlay.TooltipProps{})
	overlay.Popover(c.Key(menuKey{"plus", id}), trigger, &open, overlay.PopoverProps{Placement: overlay.Top}, func() {
		empty := strings.TrimSpace(*m.draft(id)) == ""
		ui.Column(c).Width(248).Gap(4).Children(func() {
			if plusMenuItem(c, tk, lucide.Paperclip(), locales.AttachFiles()) {
				open = false
				m.openFilePicker(id)
			}
			if plusMenuItem(c, tk, lucide.AtSign(), locales.ComposerMentionFile()) {
				open = false
				m.insertTrigger(id, '@')
				handle.Focus(c)
			}
			if plusMenuItem(c, tk, lucide.Sparkles(), locales.ComposerSkills()) {
				open = false
				m.insertTrigger(id, '$')
				handle.Focus(c)
			}

			// Snippets quick-insert chips.
			snippets := m.allSnippets()
			if len(snippets) > 0 || m.snippetStore() != nil {
				ui.Box(c).Height(1).Margin(4, 0).Background(tk.BorderSecondary)
				ui.Row(c).AlignItems(ui.Center).Padding(0, 4).Children(func() {
					ui.Text(c, locales.SnippetsMenu()).Grow(1).FontSize(11).FontWeight(500).TextColor(tk.TextDescription)
					if m.snippetStore() != nil {
						manage := ui.ButtonBase(c).Label(locales.SnippetsManage()).Padding(2, 6).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
						if manage.Hovered() {
							manage.Background(tk.FillQuaternary)
						}
						manage.Children(func() {
							ui.Text(c, locales.SnippetsManage()).FontSize(11).TextColor(tk.Primary)
						})
						if manage.Clicked() {
							open = false
							m.snippetsDlg = snippetsDialogState{open: true}
						}
					}
				})
				ui.Row(c).Gap(4).Wrap().Padding(0, 2).Children(func() {
					for _, sn := range snippets {
						if compactChip(c.Key(menuKey{"sn:" + sn.key, id}), tk, sn.name, false, false) {
							open = false
							draft := m.draft(id)
							next := sn.text
							if strings.TrimSpace(*draft) != "" {
								next = strings.TrimRight(*draft, " \n") + "\n\n" + sn.text
							}
							m.queueDraftReplace(id, next)
							handle.Focus(c)
						}
					}
				})
			}

			// Workflows & Delegate require a persisted session.
			if isDraftSession(id) {
				return
			}
			// Workflows (direct 1-click launch of DAG workflow on current draft).
			workflows := m.allWorkflowGraphs(m.sessionProjectDir(id))
			if len(workflows) > 0 {
				ui.Box(c).Height(1).Margin(4, 0).Background(tk.BorderSecondary)
				ui.Text(c, locales.WorkflowMenu()).Padding(0, 4).FontSize(11).FontWeight(500).TextColor(tk.TextDescription)
				ui.Row(c).Gap(4).Wrap().Padding(0, 2).Children(func() {
					for _, g := range workflows {
						if compactChip(c.Key(menuKey{"wf:" + g.ID, id}), tk, g.Name, false, empty) {
							open = false
							if err := m.launchWorkflowFromComposer(id, g); err != nil {
								m.sendFailure = sendFailureMessage(err)
							}
						}
					}
				})
			}

			// Delegate to other agents (direct 1-click).
			providers := m.core.Providers()
			if len(providers) > 0 {
				busy := m.delegating[id]
				ui.Box(c).Height(1).Margin(4, 0).Background(tk.BorderSecondary)
				ui.Text(c, locales.Delegate()).Padding(0, 4).FontSize(11).FontWeight(500).TextColor(tk.TextDescription)
				ui.Row(c).Gap(4).Wrap().Padding(0, 2).Children(func() {
					for _, p := range providers {
						if compactChip(c.Key(menuKey{"del:" + string(p), id}), tk, locales.DelegateTo(providerName(p)), false, empty || busy) {
							open = false
							m.delegate(s, []agent.Provider{p})
						}
					}
					if len(providers) > 1 {
						allLabel := locales.DelegateBoth()
						if len(providers) > 2 {
							allLabel = locales.DelegateAll()
						}
						if compactChip(c.Key(menuKey{"del:all", id}), tk, allLabel, false, empty || busy) {
							open = false
							m.delegate(s, providers)
						}
					}
				})
			}
		})
	})
	m.plusOpen[id] = open
}

func plusMenuItem(c *ui.Context, tk *theme.Tokens, icon *ui.SVG, label string) bool {
	row := ui.ButtonBase(c).Label(label).FillWidth().Row().Gap(8).Padding(6, 8).Radius(tk.BorderRadiusSM).
		AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillQuaternary)
	}
	row.Children(func() {
		ui.Icon(c, icon).FontSize(14).TextColor(tk.TextSecondary).Shrink(0)
		ui.Text(c, label).FontSize(13).TextColor(tk.Text).SingleLine()
	})
	return row.Clicked()
}

func compactChip(c *ui.Context, tk *theme.Tokens, label string, active, disabled bool) bool {
	chip := ui.ButtonBase(c).Label(label).Row().Padding(4, 8).Radius(tk.BorderRadiusSM).
		AlignItems(ui.Center).Disabled(disabled).Cursor(ui.CursorPointer)
	switch {
	case active:
		chip.Background(tk.Primary)
	case chip.Hovered() && !disabled:
		chip.Background(tk.FillTertiary)
	default:
		chip.Background(tk.FillQuaternary)
	}
	if disabled {
		chip.Opacity(0.45).Cursor(ui.CursorNotAllowed)
	}
	txtColor := tk.Text
	if active {
		txtColor = tk.BgLayout
	}
	chip.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(txtColor).SingleLine()
	})
	return chip.Clicked() && !disabled
}

func isFastServiceTier(tier string) bool {
	t := strings.ToLower(strings.TrimSpace(tier))
	return t != "" && t != "default" && t != "standard" && t != "flex"
}

func (m *Model) fastTierID(s agent.Snapshot) string {
	models := m.core.Models(s.Provider)
	chosen := s.ModelChoice
	if chosen == "" {
		chosen = s.Model
	}
	for _, md := range models {
		if md.FastTier != "" && (chosen == "" && md.IsDefault || md.ID == chosen || md.Runs == chosen) {
			return md.FastTier
		}
	}
	for _, md := range models {
		if md.FastTier != "" {
			return md.FastTier
		}
	}
	return "priority"
}

func (m *Model) toggleFastMode(c *ui.Context, s agent.Snapshot) {
	next := m.fastTierID(s)
	if isFastServiceTier(s.ServiceTier) {
		next = "default"
	}
	if isDraftSession(s.ID) {
		m.newSession.serviceTier = next
		return
	}
	if err := m.core.SetServiceTier(s.ID, next); err != nil {
		m.showModelError(c, err)
		return
	}
	m.Refresh()
}

func (m *Model) composerFastToggle(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	fastOn := isFastServiceTier(s.ServiceTier)
	tip := locales.ComposerFastOff()
	if fastOn {
		tip = locales.ComposerFastOn()
	}
	btn := ui.ButtonBase(c.Key(menuKey{"fast-btn", s.ID})).Label(locales.ComposerFastMode()).
		Size(24, 24).Radius(12).Center().Shrink(0).Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Background(tk.FillQuaternary)
	}
	btn.Children(func() {
		if fastOn {
			ui.Icon(c, fastBoltFilled).FontSize(12).TextColor(tk.Text)
		} else {
			ui.Icon(c, lucide.Zap()).FontSize(12).TextColor(tk.TextTertiary)
		}
	})
	overlay.Tooltip(c, btn, tip, overlay.TooltipProps{})
	if btn.Clicked() {
		m.toggleFastMode(c, s)
	}
}

func (m *Model) composerSettingsMenu(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	id := s.ID
	if m.modelMenuOpen == nil {
		m.modelMenuOpen = map[string]bool{}
	}
	open := m.modelMenuOpen[id]
	models := m.core.Models(s.Provider)
	modelLabel, effortLabel := modelSummary(models, s)

	trigger := ui.ButtonBase(c.Key(menuKey{"model-btn", id})).Label(locales.ComposerSessionSettings()).
		Row().Gap(4).Padding(0, 6).Height(24).Radius(12).AlignItems(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	if trigger.Hovered() || open {
		trigger.Background(tk.FillQuaternary)
	}
	trigger.Children(func() {
		ui.Text(c, modelLabel).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
		if effortLabel != "" {
			ui.Text(c, effortLabel).FontSize(11).TextColor(tk.TextTertiary).SingleLine()
		}
		perm := effectiveApprovalPermission(s)
		permLabel := permissionName(perm)
		if permLabel != "" {
			ui.Text(c, "·").FontSize(11).TextColor(tk.TextQuaternary).SingleLine()
			if perm == agent.PermissionAuto {
				ui.Icon(c, lucide.ShieldAlert()).FontSize(11).TextColor(tk.WarningText).Shrink(0)
				ui.Text(c, permLabel).FontSize(11).FontWeight(600).TextColor(tk.WarningText).SingleLine()
			} else {
				ui.Text(c, permLabel).FontSize(11).FontWeight(500).TextColor(tk.TextSecondary).SingleLine()
			}
		}
	})
	overlay.Popover(c.Key(menuKey{"model", id}), trigger, &open, overlay.PopoverProps{Placement: overlay.Top}, func() {
		ui.Column(c).Width(272).Gap(10).Children(func() {
			// 1. Model list (direct 1-click selection, no nested popup).
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.ModelLabel()).Padding(0, 4).FontSize(11).FontWeight(500).TextColor(tk.TextDescription)
				ui.Scroll(c).MaxHeight(180).Gap(2).Children(func() {
					for _, opt := range modelOptions(models, s.ModelChoice) {
						selected := opt.Value == s.ModelChoice
						if settingsChoiceRow(c.Key(menuKey{"md:" + opt.Value, id}), tk, opt.Label, "", selected) {
							if opt.Value != s.ModelChoice {
								m.showModelError(c, m.chooseModel(s, opt.Value))
							}
						}
					}
				})
			})

			// 2. Reasoning Effort pills (when the active model exposes efforts).
			if efforts := effortsFor(models, s); len(efforts) > 0 {
				ui.Box(c).Height(1).Background(tk.BorderSecondary)
				ui.Column(c).Gap(6).Children(func() {
					ui.Text(c, locales.EffortLabel()).Padding(0, 4).FontSize(11).FontWeight(500).TextColor(tk.TextDescription)
					ui.Row(c).Gap(4).Wrap().Padding(0, 2).Children(func() {
						for _, opt := range effortOptions(efforts) {
							if compactChip(c.Key(menuKey{"ef:" + opt.Value, id}), tk, opt.Label, opt.Value == s.Effort, false) {
								if opt.Value != s.Effort {
									m.showModelError(c, m.chooseEffort(s, opt.Value))
								}
							}
						}
					})
				})
			}

			// 2b. Fast Mode toggle (serviceTier, e.g. Codex Fast Mode).
			if agent.CapabilitiesFor(s.Provider).SupportsServiceTier {
				ui.Box(c).Height(1).Background(tk.BorderSecondary)
				fastOn := isFastServiceTier(s.ServiceTier)
				if settingsChoiceRow(c.Key(menuKey{"fast-row", id}), tk, locales.ComposerFastMode(), "", fastOn) {
					m.toggleFastMode(c, s)
				}
			}

			// 3. Orthogonal Plan Mode toggle (combinable with any approval permission, including Auto).
			ui.Box(c).Height(1).Background(tk.BorderSecondary)
			planOn := isPlanModeActive(s)
			planDesc := locales.PlanModeDesc()
			if !agent.Supports(s.Provider, agent.PermissionPlan) {
				planDesc = locales.PermissionUnsupported()
			}
			if settingsChoiceRow(c.Key(menuKey{"plan-mode", id}), tk, locales.PlanModeLabel(), planDesc, planOn) {
				m.togglePlanMode(c, s)
			}

			// 4. Approval permission mode (orthogonal to Plan Mode).
			ui.Box(c).Height(1).Background(tk.BorderSecondary)
			ui.Column(c).Gap(2).Children(func() {
				ui.Text(c, locales.PermissionLabel()).Padding(0, 4).FontSize(11).FontWeight(500).TextColor(tk.TextDescription)
				curPerm := string(effectiveApprovalPermission(s))
				for _, opt := range approvalPermissionOptions(s.Provider) {
					if settingsChoiceRow(c.Key(menuKey{"pm:" + opt.Value, id}), tk, opt.Label, opt.Detail, opt.Value == curPerm) {
						if opt.Value != curPerm {
							m.setPermission(c, s, agent.Permission(opt.Value))
						}
						open = false
					}
				}
			})
		})
	})
	m.modelMenuOpen[id] = open
}

func settingsChoiceRow(c *ui.Context, tk *theme.Tokens, label, detail string, selected bool) bool {
	row := ui.ButtonBase(c).Label(label).FillWidth().Row().Gap(8).Padding(6, 8).Radius(tk.BorderRadiusSM).
		AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(tk.FillQuaternary)
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			w := ui.Text(c, label).FontSize(13).TextColor(tk.Text).SingleLine()
			if selected {
				w.FontWeight(500)
			}
			if detail != "" {
				ui.Text(c, detail).FontSize(11).TextColor(tk.TextDescription).MaxLines(2)
			}
		})
		if selected {
			ui.Icon(c, lucide.Check()).FontSize(14).TextColor(tk.Primary).Shrink(0)
		}
	})
	return row.Clicked()
}

// onComposerKey handles completion navigation (Up/Down/Tab/Enter/Escape),
// prompt history (Up/Down on an empty/single-line draft), and plain Enter to
// send. It runs outside the build, so it reads the text from k and leaves
// toasts to the next frame.
func (m *Model) onComposerKey(id string, k ui.TextKey) bool {
	if k.Mods == ui.Shift && k.Key == ui.KeyTab {
		if s, ok := m.session(id); ok {
			m.togglePlanMode(nil, s)
			return true
		}
		if isDraftSession(id) {
			m.togglePlanMode(nil, m.draftSnapshot())
			return true
		}
	}
	if k.Mods != 0 {
		return false
	}
	cur := k.Text()
	*m.draft(id) = cur
	if s, ok := m.session(id); ok {
		if ac, open := m.activeCompletion(s, cur); open {
			if ac.trigger == '@' && ac.query == "" && (k.Key == ui.KeyLeft || k.Key == ui.KeyRight) {
				if k.Key == ui.KeyRight {
					m.completeTab = (m.completeTab + 1) % completeTabCount
				} else {
					m.completeTab = (m.completeTab + completeTabCount - 1) % completeTabCount
				}
				m.completeIdx = 0
				m.completeShown = -1
				return true
			}
			if len(ac.items) > 0 {
				switch k.Key {
				case ui.KeyDown:
					m.completeIdx = (m.completeIdx + 1) % len(ac.items)
					return true
				case ui.KeyUp:
					if m.completeIdx <= 0 {
						m.completeIdx = len(ac.items) - 1
					} else {
						m.completeIdx--
					}
					return true
				case ui.KeyEscape:
					m.completeDismissed = true
					return true
				case ui.KeyTab:
					item := ac.items[max(m.completeIdx, 0)]
					next := m.acceptCompletion(id, cur, ac.start, item)
					m.queueDraftReplace(id, next)
					m.completeIdx = 0
					return true
				case ui.KeyEnter:
					if m.completeIdx < 0 {
						break // nothing picked: the text goes as typed
					}
					item := ac.items[m.completeIdx]
					if ac.trigger != '/' || !item.exact {
						next := m.acceptCompletion(id, cur, ac.start, item)
						m.queueDraftReplace(id, next)
						m.completeIdx = 0
						return true
					}
				}
			} else if k.Key == ui.KeyEscape {
				m.completeDismissed = true
				return true
			}
		}
		if (k.Key == ui.KeyUp || k.Key == ui.KeyDown) && !strings.Contains(cur, "\n") {
			if m.stepHistory(s, cur, k) {
				return true
			}
		}
		if k.Key == ui.KeyEscape && m.editResend[id] {
			delete(m.editResend, id)
			return true
		}
		if k.Key == ui.KeyEscape && isDraftSession(id) && cur == "" && len(m.attached[id]) == 0 {
			m.closeDraftSession()
			return true
		}
		// Ghost-text follow-up suggestion: Tab / Right accepts into the draft, Esc dismisses.
		if cur == "" {
			if sug := m.activeSuggestion(s); sug != "" {
				switch k.Key {
				case ui.KeyTab, ui.KeyRight:
					m.queueDraftReplace(id, sug)
					return true
				case ui.KeyEscape:
					m.dismissSuggestion(s)
					return true
				}
			}
		}
	}
	if k.Key != ui.KeyEnter {
		return false
	}
	if !m.canSend(id) {
		return true
	}
	delete(m.historyIdx, id)
	delete(m.historySaved, id)
	if err := m.sendComposed(id); err != nil {
		if !errors.Is(err, errDraftProblem) && !errors.Is(err, errDraftCreating) {
			m.sendFailure = sendFailureMessage(err)
		}
		return true
	}
	// Empty once sent; a command short of its argument stays.
	after := *m.draft(id)
	k.SetText(after)
	*m.boundDraft(id) = after
	if m.composerLast == nil {
		m.composerLast = map[string]string{}
	}
	m.composerLast[id] = after
	delete(m.pendingDraft, id)
	return true
}

// stepHistory recalls prior user messages with Up/Down when the composer is
// empty or already browsing history.
func (m *Model) stepHistory(s agent.Snapshot, cur string, k ui.TextKey) bool {
	var hist []string
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Kind == agent.ItemUser && strings.TrimSpace(s.Items[i].Text) != "" {
			hist = append(hist, s.Items[i].Text)
		}
	}
	if len(hist) == 0 {
		return false
	}
	idx := m.historyIdx[s.ID]
	if k.Key == ui.KeyUp {
		if idx == 0 && strings.TrimSpace(cur) != "" {
			return false
		}
		if idx == 0 {
			m.historySaved[s.ID] = cur
		}
		if idx < len(hist) {
			idx++
		}
		m.historyIdx[s.ID] = idx
		next := hist[idx-1]
		m.queueDraftReplace(s.ID, next)
		return true
	}
	// KeyDown
	if idx == 0 {
		return false
	}
	idx--
	m.historyIdx[s.ID] = idx
	next := m.historySaved[s.ID]
	if idx > 0 {
		next = hist[idx-1]
	} else {
		delete(m.historySaved, s.ID)
	}
	m.queueDraftReplace(s.ID, next)
	return true
}

func (m *Model) contextMeter(c *ui.Context, tk *theme.Tokens, s agent.Snapshot) {
	if m.contextMenuOpen == nil {
		m.contextMenuOpen = map[string]bool{}
	}
	open := m.contextMenuOpen[s.ID]
	pct, ok := s.Usage.ContextPercent()
	tip := locales.ContextEmpty()
	color := tk.TextTertiary
	if ok {
		tip = locales.ContextDetail(strconv.Itoa(pct), compactCount(s.Usage.ContextUsed), compactCount(s.Usage.ContextWindow))
		switch {
		case pct >= 90:
			color = tk.ErrorText
		case pct >= 75:
			color = tk.WarningText
		default:
			color = tk.TextSecondary
		}
	}
	trigger := ui.ButtonBase(c.Key(menuKey{"ctx-btn", s.ID})).Label(tip).
		Row().Gap(4).Padding(0, 6).Height(24).Radius(12).AlignItems(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	if trigger.Hovered() || open {
		trigger.Background(tk.FillQuaternary)
	}
	frac := float32(min(max(pct, 0), 100)) / 100
	track := tk.BorderSecondary
	trigger.Children(func() {
		ui.Box(c).Size(15, 15).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			const stroke = float32(1.5)
			cx, cy, rad := r.X+r.W/2, r.Y+r.H/2, r.W/2-stroke
			var ring ui.Path
			pt.StrokePath(ring.Circle(cx, cy, rad), stroke, track)
			if frac <= 0 {
				return
			}
			var arc ui.Path
			steps := max(2, int(64*frac))
			for i := 0; i <= steps; i++ {
				a := float64(frac) * 2 * math.Pi * float64(i) / float64(steps)
				x, y := cx+rad*float32(math.Sin(a)), cy-rad*float32(math.Cos(a))
				if i == 0 {
					arc.MoveTo(x, y)
				} else {
					arc.LineTo(x, y)
				}
			}
			pt.StrokePath(arc.Cap(ui.RoundCap), stroke, color)
		})
		if ok && pct > 0 {
			ui.Text(c, strconv.Itoa(pct)+"%").Font("monospace").FontSize(11).TextColor(color).SingleLine()
		}
	})
	overlay.Tooltip(c, trigger, tip, overlay.TooltipProps{})
	overlay.Popover(c.Key(menuKey{"ctx-pop", s.ID}), trigger, &open, overlay.PopoverProps{Placement: overlay.Top}, func() {
		ui.Column(c).Width(240).Gap(8).Children(func() {
			ui.Text(c, tip).FontSize(12).FontWeight(500).TextColor(tk.Text)
			if uText := usageText(s.Usage); uText != "" {
				costStr := ""
				if cost := agent.EstimateCostUSD(s.Provider, s.Model, s.Usage); cost > 0 {
					costStr = " · ~" + agent.FormatCostUSD(cost)
				}
				ui.Text(c, uText+costStr).Font("monospace").FontSize(11).TextColor(tk.TextDescription)
			}
			if !isDraftSession(s.ID) {
				ui.Box(c).Height(1).Background(tk.BorderSecondary)
				if action.Button(c.Key(menuKey{"ctx-compact", s.ID}), locales.SlashCompact(), action.ButtonProps{Size: theme.Small}).
					FillWidth().Disabled(s.Status.Busy()).Clicked() {
					open = false
					m.slashCompact(s, "")
				}
			}
		})
	})
	m.contextMenuOpen[s.ID] = open
}

func (m *Model) sendButton(c *ui.Context, tk *theme.Tokens, id string) {
	empty := !m.canSend(id)
	b := ui.ButtonBase(c).Label(m.sendLabel(id)).Size(28, 28).Radius(14).Center().Shrink(0).
		Disabled(empty).Cursor(ui.CursorPointer)
	b.Background(tk.Primary).TextColor(tk.BgLayout)
	if empty {
		b.Opacity(0.35).Cursor(ui.CursorNotAllowed)
	}
	b.Children(func() { ui.Icon(c, lucide.ArrowUp()).FontSize(14) })
	if b.Clicked() && !empty {
		if err := m.sendComposed(id); err != nil {
			if !errors.Is(err, errDraftProblem) && !errors.Is(err, errDraftCreating) {
				m.sendFailure = sendFailureMessage(err)
			}
		}
	}
}

// stopButton ends the running turn: a round button with a filled square, as
// the agents' own clients draw it.
func (m *Model) stopButton(c *ui.Context, tk *theme.Tokens, id string) {
	stop := ui.ButtonBase(c).Label(locales.ComposerStop()).Size(28, 28).Radius(14).Center().Shrink(0).
		Border(1, tk.Border).Background(tk.BgContainer).TextColor(tk.Text).Cursor(ui.CursorPointer)
	stop.Children(func() { ui.Icon(c, stopGlyph).FontSize(10) })
	overlay.Tooltip(c, stop, locales.ComposerStop(), overlay.TooltipProps{})
	if !stop.Clicked() {
		return
	}
	if err := m.core.Interrupt(id); err != nil {
		slog.Warn("stopping the agent failed", "error", err)
		feedback.ShowToast(c, feedback.ToastProps{Title: locales.StopFailed(), Type: feedback.ToastError})
	}
}
