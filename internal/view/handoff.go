package view

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/overlay"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/changes"
	"agent-desk/internal/config"
	"agent-desk/internal/router"
	"agent-desk/locales"
)

type handoffKey string

type handoffDialogState struct {
	open           bool
	sourceID       string
	target         agent.Provider
	targetCwd      string
	worktree       bool
	picking        bool
	creating       bool
	includeHistory bool
	includeDiff    bool
	includeSteps   bool
	note           string
	problem        string
}

func (m *Model) routingSettings() config.RoutingSettings {
	if m.settings.hooks != nil && m.settings.hooks.Store != nil {
		return m.settings.hooks.Store.Get().Routing.Normalized()
	}
	return config.DefaultRoutingSettings()
}

// providerHeadroom returns the tightest remaining quota percentage (0..100)
// among the live quota windows for p.
func (m *Model) providerHeadroom(p agent.Provider) (int, bool) {
	return router.Headroom(p, m.quotas)
}

// bestQuotaProvider returns the healthiest provider from list using the shared
// backend router (remaining headroom + fallback priority order).
func (m *Model) bestQuotaProvider(list []agent.Provider) (agent.Provider, bool) {
	dec, err := router.Select(router.Request{
		Preferred:     router.AutoProvider,
		AllowFallback: true,
		Available:     list,
		Quotas:        m.quotas,
		Settings:      m.routingSettings(),
	})
	if err != nil {
		return "", false
	}
	return dec.Provider, dec.HasQuota || dec.Provider != ""
}

// previewAutoRoute returns the current live decision for @auto across all
// registered providers.
func (m *Model) previewAutoRoute() (router.Decision, bool) {
	dec, err := router.Select(router.Request{
		Preferred:     router.AutoProvider,
		AllowFallback: true,
		Available:     m.core.Providers(),
		Quotas:        m.quotas,
		Settings:      m.routingSettings(),
	})
	if err != nil {
		return router.Decision{}, false
	}
	return dec, true
}

func (m *Model) handoffCandidates(exclude agent.Provider) []agent.Provider {
	var out []agent.Provider
	for _, p := range m.core.Providers() {
		if p != exclude {
			out = append(out, p)
		}
	}
	return out
}

func (m *Model) openHandoffDialog(s agent.Snapshot) {
	otherCandidates := m.handoffCandidates(s.Provider)
	var target agent.Provider
	if best, ok := m.bestQuotaProvider(otherCandidates); ok {
		target = best
	} else if len(otherCandidates) > 0 {
		target = otherCandidates[0]
	} else if s.Provider.Valid() {
		target = s.Provider
	} else if all := m.core.Providers(); len(all) > 0 {
		target = all[0]
	}
	targetCwd := s.Cwd
	if targetCwd == "" {
		targetCwd = projectOf(s)
	}
	if targetCwd == "" {
		targetCwd = m.home
	}
	m.handoff = handoffDialogState{
		open:           true,
		sourceID:       s.ID,
		target:         target,
		targetCwd:      targetCwd,
		includeHistory: true,
		includeDiff:    true,
		includeSteps:   len(s.Steps) > 0,
	}
}

func (m *Model) chooseHandoffFolder() {
	if m.handoff.picking || m.handoff.creating || m.pickFolder == nil {
		return
	}
	if m.post == nil {
		path, err := m.pickFolder()
		if err != nil {
			slog.Warn("handoff folder picker failed", "error", err)
			return
		}
		if path != "" {
			m.handoff.targetCwd = path
			m.handoff.problem = ""
		}
		return
	}
	m.handoff.picking = true
	pick, post := m.pickFolder, m.post
	m.background(func() {
		path, err := pick()
		m.toMain(post, func() {
			m.handoff.picking = false
			if err != nil {
				slog.Warn("handoff folder picker failed", "error", err)
				return
			}
			if path != "" {
				m.handoff.targetCwd = path
				m.handoff.problem = ""
			}
		})
	})
}

func (m *Model) quotaHintTag(c *ui.Context, p agent.Provider, best agent.Provider, hasBest bool) {
	rem, ok := m.providerHeadroom(p)
	if !ok {
		return
	}
	if rem <= 15 {
		display.Tag(c, locales.HandoffQuotaTight(strconv.Itoa(rem)), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
	} else {
		var color display.TagColor
		if hasBest && p == best {
			color = display.TagSuccess
		}
		display.Tag(c, locales.HandoffQuotaLeft(strconv.Itoa(rem)), display.TagProps{Size: theme.Small, Color: color}).Shrink(0)
	}
	if hasBest && p == best && rem > 15 {
		display.Tag(c, locales.HandoffRecommended(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
	}
}

func (m *Model) handoffModal(c *ui.Context, tk *theme.Tokens) {
	src, ok := m.session(m.handoff.sourceID)
	if !ok {
		closedDialog(c, &m.handoff.open)
		return
	}
	allProviders := m.core.Providers()
	best, hasBest := m.bestQuotaProvider(allProviders)
	srcCwdClean := ""
	if strings.TrimSpace(src.Cwd) != "" {
		srcCwdClean = filepath.Clean(strings.TrimSpace(src.Cwd))
	}
	targetResolved := m.resolveExistingDir(m.handoff.targetCwd)
	isCrossFolder := targetResolved != "" && srcCwdClean != "" && filepath.Clean(targetResolved) != srcCwdClean

	feedback.Modal(c, &m.handoff.open, feedback.ModalProps{
		Title:    locales.HandoffTitle(),
		Width:    560,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			ui.Text(c, locales.HandoffDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			if len(allProviders) == 0 {
				ui.Text(c, locales.HandoffNoOther()).TextColor(tk.WarningText)
				return
			}

			// Target Engine (includes current engine so users can hand off across folders with the same engine).
			ui.Column(c).Gap(6).Children(func() {
				formLabel(c, tk, locales.HandoffTarget())
				for _, p := range allProviders {
					selected := p == m.handoff.target
					card := ui.ButtonBase(c.Key(handoffKey(p))).Label(providerName(p)).
						Row().Padding(9, 12).Gap(8).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Cursor(ui.CursorPointer)
					if selected {
						card.Background(tk.FillSecondary).Border(1, tk.Primary)
					} else {
						card.Background(tk.FillQuaternary).Border(1, tk.BorderSecondary)
						if card.Hovered() {
							card.Background(tk.FillTertiary)
						}
					}
					card.Children(func() {
						providerAvatar(c, tk, p, agent.StatusIdle, 22)
						ui.Text(c, providerName(p)).Grow(1).FontWeight(500).TextColor(tk.Text)
						if p == src.Provider {
							display.Tag(c, locales.HandoffCurrentEngine(), display.TagProps{Size: theme.Small}).Shrink(0)
						}
						m.quotaHintTag(c, p, best, hasBest)
					})
					if card.Clicked() {
						m.handoff.target = p
						m.handoff.problem = ""
					}
				}
			})

			// Target Folder (editable path + native folder picker + quick known-project switcher).
			ui.Column(c).Gap(6).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					formLabel(c, tk, locales.HandoffTargetFolder())
					if isCrossFolder {
						display.Tag(c, locales.HandoffCrossFolderBadge(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
					}
				})
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Grow(1).MinWidth(0).Children(func() {
						field.Input(c.Key(handoffKey("target-cwd")), &m.handoff.targetCwd, field.InputProps{
							Size:        theme.Small,
							Placeholder: "/path/to/project",
						}).Label(locales.HandoffTargetFolder())
					})
					if action.Button(c.Key(handoffKey("choose-cwd")), locales.NewSessionChoose(), action.ButtonProps{
						Size: theme.Small,
					}).Disabled(m.handoff.picking || m.handoff.creating).Shrink(0).Clicked() {
						m.chooseHandoffFolder()
					}
				})
				if projects := m.knownProjectPaths(projectOf(src)); len(projects) > 1 {
					ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
						shown := 0
						for _, dir := range projects {
							if shown >= 6 {
								break
							}
							shown++
							projDir := dir
							name := filepath.Base(projDir)
							if env, ok := m.environmentFor(projDir); ok && strings.TrimSpace(env.DisplayName()) != "" {
								name = env.DisplayName()
							}
							active := targetResolved != "" && filepath.Clean(targetResolved) == filepath.Clean(projDir)
							chip := ui.ButtonBase(c.Key(handoffKey("proj:"+projDir))).Label(locales.HandoffTargetFolder()+" "+name).
								Row().Gap(4).Padding(3, 8).Radius(tk.BorderRadiusSM).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if active {
								chip.Background(tk.PrimaryBg).Border(1, tk.Primary)
							} else {
								chip.Background(tk.FillQuaternary).Border(1, tk.BorderSecondary)
								if chip.Hovered() {
									chip.Background(tk.FillTertiary)
								}
							}
							chip.Children(func() {
								iconCol := tk.TextTertiary
								txtCol := tk.TextSecondary
								if active {
									iconCol = tk.Primary
									txtCol = tk.PrimaryText
								}
								ui.Icon(c, lucide.Folder()).FontSize(11).TextColor(iconCol).Shrink(0)
								ui.Text(c, name).FontSize(11).TextColor(txtCol).SingleLine().MaxWidth(150)
							})
							overlay.Tooltip(c, chip, m.displayPath(projDir), overlay.TooltipProps{})
							if chip.Clicked() {
								m.handoff.targetCwd = projDir
								m.handoff.problem = ""
							}
						}
					})
				}
				choice.Checkbox(c.Key(handoffKey("worktree")), &m.handoff.worktree, locales.ArenaIsolateWorktree(), choice.CheckboxProps{})
			})

			ui.Column(c).Gap(6).Children(func() {
				choice.Checkbox(c, &m.handoff.includeHistory, locales.HandoffIncludeHistory(), choice.CheckboxProps{})
				choice.Checkbox(c, &m.handoff.includeDiff, locales.HandoffIncludeDiff(), choice.CheckboxProps{})
				if len(src.Steps) > 0 {
					choice.Checkbox(c, &m.handoff.includeSteps, locales.HandoffIncludeSteps(), choice.CheckboxProps{})
				}
			})

			ui.Column(c).Gap(4).Children(func() {
				formLabel(c, tk, locales.HandoffNote())
				field.TextArea(c, &m.handoff.note, field.TextAreaProps{
					Placeholder: locales.HandoffNotePlaceholder(),
					MinRows:     2,
					MaxRows:     5,
				}).Label(locales.HandoffNote())
			})

			if m.handoff.problem != "" {
				ui.Text(c, m.handoff.problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
			}

			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if action.Button(c, locales.NewSessionCancel(), action.ButtonProps{}).Disabled(m.handoff.creating).Clicked() {
					m.handoff = handoffDialogState{}
				}
				if action.Button(c, locales.HandoffConfirm(), action.ButtonProps{Variant: action.Primary}).
					Disabled(!m.handoff.target.Valid() || m.handoff.creating).Clicked() {
					m.executeHandoff(src)
				}
			})
		})
	})
}

func (m *Model) executeHandoff(src agent.Snapshot) {
	if m.handoff.creating {
		return
	}
	target := m.handoff.target
	if !target.Valid() {
		return
	}
	rawCwd := strings.TrimSpace(m.handoff.targetCwd)
	if rawCwd == "" {
		rawCwd = src.Cwd
	}
	var targetCwd string
	if rawCwd == strings.TrimSpace(src.Cwd) || (projectOf(src) != "" && rawCwd == projectOf(src)) {
		targetCwd = rawCwd
	} else {
		targetCwd = m.resolveExistingDir(rawCwd)
		if targetCwd == "" {
			m.handoff.problem = locales.NewSessionFolderInvalid()
			return
		}
	}

	perm, ok := agent.SupportedWithin(target, agent.Freedom(src.Provider, src.Permission))
	planMode := isPlanModeActive(src)
	if !ok || (planMode && !agent.Supports(target, agent.PermissionPlan)) {
		m.handoff.problem = locales.PermissionUnsupported()
		return
	}

	envVars, setupScript := m.projectAndAccountEnv(targetCwd, target)
	req := app.NewSessionRequest{
		Provider:    target,
		Cwd:         targetCwd,
		Model:       m.defaultModelIn(target, targetCwd),
		Permission:  perm,
		PlanMode:    planMode || perm == agent.PermissionPlan,
		Worktree:    m.handoff.worktree,
		Env:         envVars,
		SetupScript: setupScript,
	}
	crossFolder := src.Cwd != "" && filepath.Clean(targetCwd) != filepath.Clean(src.Cwd)
	title := sessionTitle(src) + " → " + providerName(target)
	if crossFolder {
		folderName := filepath.Base(targetCwd)
		if target == src.Provider {
			title = sessionTitle(src) + " → " + folderName
		} else {
			title = fmt.Sprintf("%s → %s (%s)", sessionTitle(src), providerName(target), folderName)
		}
	}
	prompt := m.buildHandoffPrompt(src, targetCwd)
	toastTitle := locales.HandoffDone(providerName(target))
	if crossFolder {
		toastTitle = locales.HandoffDoneFolder(providerName(target), filepath.Base(targetCwd))
	}

	run := func() (string, error) {
		id, err := m.core.NewSession(req)
		if err != nil {
			return "", err
		}
		_ = m.core.Rename(id, title)
		if err := m.core.Send(id, prompt); err != nil {
			slog.Warn("sending handoff prompt failed", "error", err)
			return id, err
		}
		return id, nil
	}
	finish := func(id string, err error) {
		m.handoff.creating = false
		if err != nil && id == "" {
			slog.Warn("creating handoff session failed", "error", err)
			m.handoff.problem = locales.HandoffFailed()
			return
		}
		if err != nil && id != "" {
			*m.draft(id) = prompt
		}
		m.handoff = handoffDialogState{}
		m.lastCwd = targetCwd
		m.Refresh()
		m.Select(id)
		m.showSession()
		m.toast(feedback.ToastProps{Title: toastTitle, Type: feedback.ToastSuccess})
	}

	if !req.Worktree || m.post == nil {
		id, err := run()
		finish(id, err)
		return
	}
	m.handoff.creating = true
	m.handoff.problem = ""
	post := m.post
	m.background(func() {
		id, err := run()
		post(func() { finish(id, err) })
	})
}

func (m *Model) buildHandoffPrompt(src agent.Snapshot, targetCwd string) string {
	var b strings.Builder
	crossFolder := targetCwd != "" && src.Cwd != "" && filepath.Clean(targetCwd) != filepath.Clean(src.Cwd)
	if crossFolder {
		fmt.Fprintf(&b, "You are continuing a task handed off from %s in `%s` into a new target folder `%s`.\n", providerName(src.Provider), src.Cwd, targetCwd)
	} else {
		fmt.Fprintf(&b, "You are taking over an in-progress task previously worked on by %s in `%s`.\n", providerName(src.Provider), src.Cwd)
	}
	if title := strings.TrimSpace(src.Title); title != "" {
		fmt.Fprintf(&b, "Task: %s\n", title)
	}
	if note := strings.TrimSpace(m.handoff.note); note != "" {
		fmt.Fprintf(&b, "\n### User Instructions\n%s\n", note)
	}
	if m.handoff.includeSteps && len(src.Steps) > 0 {
		b.WriteString("\n### Current Task Steps\n")
		for _, st := range src.Steps {
			mark := "[ ]"
			switch st.Status {
			case agent.StepDone:
				mark = "[x]"
			case agent.StepInProgress:
				mark = "[~]"
			case agent.StepFailed:
				mark = "[!]"
			}
			fmt.Fprintf(&b, "- %s %s\n", mark, st.Title)
		}
	}
	if m.handoff.includeDiff {
		res := m.core.Changes(src)
		if res.State == changes.Ready && len(res.Changes.Files) > 0 {
			if crossFolder {
				fmt.Fprintf(&b, "\n### Source Workspace Changes (`%s`)\n", src.Cwd)
			} else {
				b.WriteString("\n### Current Workspace Changes\n")
			}
			for _, f := range res.Changes.Files {
				fmt.Fprintf(&b, "- `%s` (%s, +%d/-%d)\n", f.Path, f.Status, f.Added, f.Deleted)
			}
		}
	}
	if m.handoff.includeHistory && len(src.Items) > 0 {
		b.WriteString("\n### Recent Conversation Context\n")
		var excerpt []agent.Item
		for i := len(src.Items) - 1; i >= 0 && len(excerpt) < 6; i-- {
			it := src.Items[i]
			if (it.Kind == agent.ItemUser || it.Kind == agent.ItemAgent) && strings.TrimSpace(it.Text) != "" {
				excerpt = append(excerpt, it)
			}
		}
		for i := len(excerpt) - 1; i >= 0; i-- {
			it := excerpt[i]
			role := "User"
			if it.Kind == agent.ItemAgent {
				role = providerName(src.Provider)
			}
			text := strings.TrimSpace(it.Text)
			if r := []rune(text); len(r) > 600 {
				text = string(r[:600]) + "…"
			}
			fmt.Fprintf(&b, "**%s**: %s\n\n", role, text)
		}
	}
	if crossFolder {
		fmt.Fprintf(&b, "Please inspect `%s` and continue the task from here.", targetCwd)
	} else {
		b.WriteString("Please inspect the current files and continue from here.")
	}
	return b.String()
}
