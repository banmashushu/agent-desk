package view

import (
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type companionModalState struct {
	open               bool
	name               string
	provider           agent.Provider
	avatarPath         string
	deliverAutomations bool
	instructions       string
}

func (m *Model) companionConfig() config.Companion {
	if m.settings.hooks != nil && m.settings.hooks.Store != nil {
		c := m.settings.hooks.Store.Get().Companion
		if c.Name == "" && c.Provider == "" && c.SessionID == "" && !c.DeliverAutomations && c.Instructions == "" {
			return config.DefaultCompanion()
		}
		return c
	}
	if m.companionFallback.Name == "" && m.companionFallback.Provider == "" && m.companionFallback.SessionID == "" {
		return config.DefaultCompanion()
	}
	return m.companionFallback
}

func (m *Model) saveCompanionConfig(c config.Companion) {
	if m.settings.hooks != nil && m.settings.hooks.Store != nil {
		s := m.settings.hooks.Store.Get()
		s.Companion = c
		if err := m.settings.hooks.Store.Save(s); err != nil {
			slog.Warn("saving companion config failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.SettingsSaveFailed(), Type: feedback.ToastError})
			return
		}
		return
	}
	m.companionFallback = c
}

func (m *Model) companionSession() (agent.Snapshot, bool) {
	id := m.companionConfig().SessionID
	if id == "" {
		return agent.Snapshot{}, false
	}
	return m.session(id)
}

func (m *Model) companionSessionID() string {
	if s, ok := m.companionSession(); ok {
		return s.ID
	}
	return ""
}

func (m *Model) companionProvider(cfg config.Companion) agent.Provider {
	provs := m.core.Providers()
	if cfg.Provider != "" {
		for _, p := range provs {
			if p == cfg.Provider {
				return p
			}
		}
	}
	if len(provs) > 0 {
		return provs[0]
	}
	return agent.Codex
}

func (m *Model) openCompanion() {
	if s, ok := m.companionSession(); ok {
		m.OpenSession(s.ID)
		m.focusComposer = true
		return
	}
	m.startFreshCompanion(m.companionConfig())
}

func (m *Model) startFreshCompanion(cfg config.Companion) {
	prov := m.companionProvider(cfg)
	cwd := m.home
	if cwd == "" {
		if s, ok := m.Selected(); ok && s.Cwd != "" {
			cwd = s.Cwd
		}
	}
	var perm agent.Permission
	if m.settings.hooks != nil && m.settings.hooks.Store != nil {
		perm = config.NewSessionPermission(m.settings.hooks.Store.Get(), m.environments(), prov, cwd)
	}
	id, err := m.core.NewSession(app.NewSessionRequest{
		Provider:   prov,
		Cwd:        cwd,
		Model:      cfg.Model,
		Permission: perm,
		Worktree:   false,
	})
	if err != nil {
		slog.Warn("creating companion session failed", "error", err)
		m.toast(feedback.ToastProps{Title: locales.NewSessionFailed(), Type: feedback.ToastError})
		return
	}
	_ = m.core.Rename(id, cfg.EffectiveName())
	cfg.Provider = prov
	cfg.SessionID = id
	m.saveCompanionConfig(cfg)
	m.Refresh()
	m.OpenSession(id)
	m.focusComposer = true
}

func (m *Model) openCompanionSettings() {
	cfg := m.companionConfig()
	m.companionDlg = companionModalState{
		open:               true,
		name:               cfg.EffectiveName(),
		provider:           m.companionProvider(cfg),
		avatarPath:         cfg.AvatarPath,
		deliverAutomations: cfg.DeliverAutomations,
		instructions:       cfg.Instructions,
	}
}

// sidebarCompanion renders the pinned personal assistant ("Dot") row at the
// very top of the sidebar, above navigation items.
func (m *Model) sidebarCompanion(c *ui.Context, tk *theme.Tokens) {
	cfg := m.companionConfig()
	s, hasSession := m.companionSession()
	active := hasSession && !m.pageOpen() && m.selected == s.ID
	name := cfg.EffectiveName()
	subtitle := locales.CompanionSubtitle()
	if hasSession {
		subtitle = providerName(s.Provider) + " · " + sessionStatus(s)
	}

	outer := ui.Row(c.Key(menuKey{"companion-row", "dot"})).Margin(4, 6, 2, 6).Padding(4, 6).Gap(4).
		AlignItems(ui.Center).Radius(tk.BorderRadius)
	if active {
		outer.Background(tk.FillSecondary)
	} else if outer.Hovered() {
		outer.Background(tk.FillQuaternary)
	}
	outer.Children(func() {
		btn := ui.ButtonBase(c).Label(name).Row().Grow(1).MinWidth(0).Gap(8).
			AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer)
		btn.Children(func() {
			m.companionAvatar(c, tk, cfg, s, hasSession, 26)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				t := ui.Text(c, name).FontSize(tk.FontSizeSM).FontWeight(600).TextColor(tk.Text).SingleLine()
				if hasSession && m.unread(s) {
					t.FontWeight(700)
				}
				ui.Text(c, subtitle).FontSize(11).TextColor(tk.TextDescription).SingleLine()
			})
			if hasSession && m.unread(s) {
				ui.Box(c).Size(8, 8).Radius(4).Background(tk.Primary).Shrink(0)
			}
		})
		if btn.Clicked() {
			m.openCompanion()
		}
		if outer.Hovered() || active {
			if action.ActionIcon(c.Key(menuKey{"companion-cfg", "dot"}), lucide.SlidersHorizontal(), small(locales.CompanionSettings())).
				Label(locales.CompanionSettings()).Clicked() {
				m.openCompanionSettings()
			}
		}
	})
}

func (m *Model) companionAvatar(c *ui.Context, tk *theme.Tokens, cfg config.Companion, s agent.Snapshot, hasSession bool, size float32) {
	ui.Box(c).Size(size, size).Shrink(0).Children(func() {
		rendered := false
		if cfg.AvatarPath != "" {
			if src, _, _, ok := m.cachedImage(cfg.AvatarPath); ok {
				ui.Box(c).Size(size, size).Radius(size / 2).Clip().Background(tk.PrimaryBg).Children(func() {
					ui.Image(c, src).Size(size, size).Radius(size / 2)
				})
				rendered = true
			}
		}
		if !rendered {
			ui.Box(c).Size(size, size).Radius(size/2).Center().
				Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder).Children(func() {
				ui.Icon(c, lucide.Sparkles()).FontSize(size * 0.52).TextColor(tk.Primary)
			})
		}
		if hasSession {
			if dot, ok := statusDotColor(tk, avatarStatus(s)); ok {
				ui.Box(c).Absolute().Right(-1).Bottom(-1).Size(8, 8).Radius(4).
					Background(dot).Border(1.5, tk.BgElevated)
			}
		}
	})
}

func (m *Model) companionModal(c *ui.Context, tk *theme.Tokens) {
	if !m.companionDlg.open {
		return
	}
	open := m.companionDlg.open
	feedback.Modal(c, &open, feedback.ModalProps{
		Title:    locales.CompanionSettings(),
		Width:    520,
		NoFooter: true,
	}, func() {
		ui.Column(c).Gap(12).Children(func() {
			// Name
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.CompanionName()).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.TextSecondary)
				field.Input(c, &m.companionDlg.name, field.InputProps{Placeholder: "Dot"})
			})
			// Engine picker
			provs := m.core.Providers()
			if len(provs) > 0 {
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, locales.CompanionEngine()).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.TextSecondary)
					ui.Row(c).Gap(6).Wrap().Children(func() {
						for _, p := range provs {
							variant := action.Default
							if p == m.companionDlg.provider {
								variant = action.Primary
							}
							if action.Button(c.Key(itemKey("comp-prov:"+string(p))), providerName(p), action.ButtonProps{
								Variant: variant, Size: theme.Small,
							}).Clicked() {
								m.companionDlg.provider = p
							}
						}
					})
				})
			}
			// Custom avatar
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.CompanionAvatar()).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.TextSecondary)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if m.companionDlg.avatarPath != "" {
						ui.Text(c, filepath.Base(m.companionDlg.avatarPath)).FontSize(12).TextColor(tk.TextDescription).SingleLine().Grow(1).MinWidth(0)
					} else {
						ui.Text(c, "Sparkles").FontSize(12).TextColor(tk.TextDescription).Grow(1)
					}
					if action.Button(c, locales.CompanionAvatarPick(), action.ButtonProps{Size: theme.Small}).Clicked() {
						m.pickCompanionAvatar()
					}
					if petName, petSheet, ok := detectCodexPet(m.home); ok {
						if action.Button(c, locales.CompanionImportPet(petName), action.ButtonProps{Size: theme.Small}).Clicked() {
							m.importCompanionPet(petName, petSheet)
						}
					}
					if m.companionDlg.avatarPath != "" {
						if action.Button(c, locales.CompanionAvatarClear(), action.ButtonProps{Size: theme.Small}).Clicked() {
							m.companionDlg.avatarPath = ""
						}
					}
				})
			})
			// Automations briefing toggle
			choice.Checkbox(c, &m.companionDlg.deliverAutomations, locales.CompanionDeliverAuto(), choice.CheckboxProps{})
			// Persona / instructions
			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, locales.CompanionInstructions()).FontSize(tk.FontSizeSM).FontWeight(500).TextColor(tk.TextSecondary)
				field.TextArea(c, &m.companionDlg.instructions, field.TextAreaProps{
					Placeholder: locales.CompanionInstructionsPlaceholder(),
					MinRows:     3,
					MaxRows:     6,
				})
			})
			// Action bar
			ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(4, 0, 0, 0).Children(func() {
				if action.Button(c, locales.CompanionNewThread(), action.ButtonProps{Size: theme.Small}).Clicked() {
					cfg := m.saveCompanionFromModal(false)
					m.companionDlg.open = false
					m.startFreshCompanion(cfg)
				}
				ui.Spacer(c)
				if action.Button(c, locales.QuitCancel(), action.ButtonProps{}).Clicked() {
					m.companionDlg.open = false
				}
				if action.Button(c, locales.EnvSave(), action.ButtonProps{Variant: action.Primary}).Clicked() {
					m.saveCompanionFromModal(true)
					m.companionDlg.open = false
				}
			})
		})
	})
	if !open {
		m.companionDlg.open = false
	}
}

func (m *Model) saveCompanionFromModal(keepSession bool) config.Companion {
	cfg := m.companionConfig()
	cfg.Name = strings.TrimSpace(m.companionDlg.name)
	if cfg.Name == "" {
		cfg.Name = "Dot"
	}
	cfg.Provider = m.companionDlg.provider
	cfg.AvatarPath = strings.TrimSpace(m.companionDlg.avatarPath)
	cfg.DeliverAutomations = m.companionDlg.deliverAutomations
	cfg.Instructions = strings.TrimSpace(m.companionDlg.instructions)
	if !keepSession {
		cfg.SessionID = ""
	}
	m.saveCompanionConfig(cfg)
	if keepSession && cfg.SessionID != "" {
		if _, ok := m.session(cfg.SessionID); ok {
			_ = m.core.Rename(cfg.SessionID, cfg.EffectiveName())
			m.Refresh()
		}
	}
	m.toast(feedback.ToastProps{Title: locales.CompanionSaved(), Type: feedback.ToastSuccess})
	return cfg
}

func (m *Model) pickCompanionAvatar() {
	if m.pickFiles == nil {
		return
	}
	if m.post == nil {
		paths, err := m.pickFiles()
		if err == nil && len(paths) > 0 && agent.ImageType(paths[0]) != "" {
			m.companionDlg.avatarPath = paths[0]
		}
		return
	}
	pick, post := m.pickFiles, m.post
	m.background(func() {
		paths, err := pick()
		if err != nil || len(paths) == 0 || agent.ImageType(paths[0]) == "" {
			return
		}
		chosen := paths[0]
		m.toMain(post, func() {
			m.companionDlg.avatarPath = chosen
		})
	})
}

func (m *Model) importCompanionPet(petName, petSheet string) {
	home := m.home
	apply := func(out string, err error) {
		if err != nil {
			slog.Warn("importing codex pet avatar failed", "error", err)
			m.toast(feedback.ToastProps{Title: locales.CompanionImportPetFailed(), Description: err.Error(), Type: feedback.ToastError})
			return
		}
		m.companionDlg.avatarPath = out
		if m.imageCache != nil {
			delete(m.imageCache, out)
		}
		m.toast(feedback.ToastProps{Title: locales.CompanionImportPetDone(petName), Type: feedback.ToastSuccess})
	}
	if m.post == nil {
		out, err := importCodexPetAvatar(home, petSheet)
		apply(out, err)
		return
	}
	post := m.post
	m.background(func() {
		out, err := importCodexPetAvatar(home, petSheet)
		m.toMain(post, func() { apply(out, err) })
	})
}

// applyCompanionInstructions prefixes the user's configured Companion persona
// instructions and a concise local workspace summary on the very first turn of
// a fresh Companion thread.
func (m *Model) applyCompanionInstructions(id, composed string) string {
	cfg := m.companionConfig()
	if cfg.SessionID == "" || cfg.SessionID != id {
		return composed
	}
	s, ok := m.session(id)
	if !ok || len(s.Items) > 0 {
		return composed
	}
	var sections []string
	if inst := strings.TrimSpace(cfg.Instructions); inst != "" {
		sections = append(sections, "[Assistant Instructions]\n"+inst)
	}
	if ctxBlock := m.companionWorkspaceContext(id); ctxBlock != "" {
		sections = append(sections, ctxBlock)
	}
	if len(sections) == 0 {
		return composed
	}
	return strings.Join(sections, "\n\n") + "\n\n[User Request]\n" + composed
}

func (m *Model) companionWorkspaceContext(companionID string) string {
	seenProj := map[string]bool{}
	var projects []string
	addProj := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || p == m.home || seenProj[p] || len(projects) >= 12 {
			return
		}
		seenProj[p] = true
		projects = append(projects, "- "+filepath.Base(p)+" ("+p+")")
	}
	if envs := m.environments(); envs != nil {
		for _, env := range envs.List() {
			addProj(env.Path)
		}
	}
	var active []string
	for _, sn := range m.sessions {
		if sn.ID == companionID || sn.ParentID != "" {
			continue
		}
		addProj(projectOf(sn))
		if len(active) < 8 {
			active = append(active, "- "+sessionTitle(sn)+" ["+providerName(sn.Provider)+", "+sessionStatus(sn)+"]")
		}
	}
	if len(projects) == 0 && len(active) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Local Agent Desk Context]\n")
	if len(projects) > 0 {
		b.WriteString("Known local projects:\n")
		b.WriteString(strings.Join(projects, "\n"))
		b.WriteByte('\n')
	}
	if len(active) > 0 {
		b.WriteString("Recent sessions:\n")
		b.WriteString(strings.Join(active, "\n"))
	}
	return strings.TrimSpace(b.String())
}
