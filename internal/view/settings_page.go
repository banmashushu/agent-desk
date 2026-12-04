package view

import (
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

const settingsWidth = 720

// settingsPage shows the settings in place of the session.
func (m *Model) settingsPage(c *ui.Context, tk *theme.Tokens) {
	m.settingsToasts(c)
	// Escape closes what is on top: a dialog or the inbox closes itself.
	if c.Shortcut(0, ui.KeyEscape) && !m.settings.confirmingClean && !m.envDlg.open && !m.palette.open && !m.inboxOpen {
		m.CloseSettings()
	}
	edge := tk.Border
	if tk.Dark {
		edge = tk.BorderSecondary
	}
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Margin(0, 8, 8, 0).
		Radius(tk.BorderRadiusLG).Background(tk.BgContainer).Border(1, edge).Clip().
		Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(12, 16, 12, 12).Children(func() {
				if action.ActionIcon(c, lucide.ArrowLeft(), small(locales.SettingsBack())).Clicked() {
					m.CloseSettings()
				}
				ui.Text(c, locales.SettingsTitle()).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text)
			})
			ui.Scroll(c).Grow(1).Basis(0).Padding(8, 24, 32, 24).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(settingsWidth).MaxWidthPercent(100).Gap(16).Children(func() {
					m.generalSettings(c, tk)
					m.appearanceSettings(c, tk)
					m.choiceSettings(c, tk)
					m.workflowSettings(c, tk)
					m.toolSettings(c, tk)
					m.agentsSettings(c, tk)
					m.archivedSettings(c, tk)
					m.worktreeSettings(c, tk)
					m.automationSettings(c, tk)
					m.remoteSettings(c, tk)
					m.aboutSettings(c, tk)
				})
			})
		})
	m.cleanDialog(c)
}

func (m *Model) generalSettings(c *ui.Context, tk *theme.Tokens) {
	settingsSection(c, tk, locales.SettingsGeneral(), func() {
		settingRow(c, tk, locales.SettingsLanguage(), locales.SettingsLanguageDesc(), func() {
			before := m.settings.language
			ui.Box(c).Width(200).Children(func() {
				field.Select(c, &m.settings.language, field.SelectProps{Options: languageOptions()}).Label(locales.SettingsLanguage())
			})
			m.chooseLanguage(before)
		})
		cur := m.settings.hooks.Store.Get()
		editor := cur.Editor
		settingRow(c, tk, locales.SettingsEditor(), locales.SettingsEditorDesc(), func() {
			ui.Box(c).Width(200).Children(func() {
				field.Select(c, &editor, field.SelectProps{Options: editorOptions()}).Label(locales.SettingsEditor())
			})
		})
		if editor != cur.Editor {
			cur.Editor = editor
			m.saveChoices(cur)
		}
	})
}

func languageOptions() []field.SelectOption {
	options := []field.SelectOption{{Value: "", Label: locales.SettingsLanguageSystem()}}
	for _, tag := range []string{"en", "zh-Hans"} {
		options = append(options, field.SelectOption{Value: tag, Label: i18n.Autonym(tag)})
	}
	return options
}

// choiceSettings are the switches, each kept as soon as it flips.
func (m *Model) choiceSettings(c *ui.Context, tk *theme.Tokens) {
	cur := m.settings.hooks.Store.Get()
	next := cur.Clone()
	providers := m.settingsProviders()
	settingsSection(c, tk, locales.SettingsNewSessions(), func() {
		switchRow(c, tk, &next.Worktree, locales.SettingsWorktree(), locales.SettingsWorktreeDesc())
		ui.Text(c, locales.SettingsPermissionDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		for _, p := range providers {
			perm := next.Permission(p)
			permissionRow(c, tk, &perm, p, agentPermissionLabel(p))
			if perm != next.Permission(p) {
				next.SetPermission(p, perm)
			}
		}
	})
	m.childModelSettings(c, tk, &next.ChildModels, providers)
	settingsSection(c, tk, locales.SettingsNotifications(), func() {
		ui.Text(c, locales.SettingsNotifyDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		switchRow(c, tk, &next.Notify.Approvals, locales.SettingsNotifyApprovals(), "")
		switchRow(c, tk, &next.Notify.Finished, locales.SettingsNotifyFinished(), "")
		switchRow(c, tk, &next.Notify.Quota, locales.SettingsNotifyQuota(), "")
	})
	if !next.Equal(cur) {
		m.saveChoices(next)
	}
}

// settingsProviders returns the three built-in engines followed by every
// additional enabled discovered or custom agent registered in core.
func (m *Model) settingsProviders() []agent.Provider {
	out := []agent.Provider{agent.Codex, agent.Claude, agent.Antigravity}
	seen := map[agent.Provider]bool{
		agent.Codex:       true,
		agent.Claude:      true,
		agent.Antigravity: true,
	}
	if m.core != nil {
		for _, p := range m.core.Providers() {
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func agentPermissionLabel(p agent.Provider) string {
	switch p {
	case agent.Codex:
		return locales.SettingsCodexPermission()
	case agent.Claude:
		return locales.SettingsClaudePermission()
	case agent.Antigravity:
		return locales.SettingsAntigravityPermission()
	default:
		return locales.SettingsAgentPermission(providerName(p))
	}
}

func (m *Model) toolSettings(c *ui.Context, tk *theme.Tokens) {
	h := m.settings.hooks
	settingsSection(c, tk, locales.SettingsTools(), func() {
		ui.Text(c, locales.SettingsToolsDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		m.toolRow(c, tk, "claude", "Claude", &m.settings.tools.Claude, h.InUse.Claude)
		m.toolRow(c, tk, "codex", "Codex", &m.settings.tools.Codex, h.InUse.Codex)
		m.toolRow(c, tk, "antigravity", "Antigravity (agy)", &m.settings.tools.Antigravity, h.InUse.Antigravity)
		m.toolRow(c, tk, "git", "Git", &m.settings.tools.Git, h.InUse.Git)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if action.Button(c, locales.SettingsToolSave(), action.ButtonProps{}).Clicked() {
				m.saveTools()
			}
			if m.hasUpgradeableCLI() {
				anyBusy := m.anyCLIUpgrading()
				lbl := locales.ToolUpgradeAll()
				if anyBusy {
					lbl = locales.ToolUpgrading()
				}
				if action.Button(c, lbl, action.ButtonProps{Size: theme.Small}).Disabled(anyBusy).Clicked() {
					m.upgradeAllCLIs()
				}
			}
			if m.needsRestart() {
				ui.Text(c, locales.SettingsRestartHint()).Grow(1).FontSize(tk.FontSizeSM).TextColor(tk.WarningText)
				if action.Button(c, locales.SettingsRestart(), action.ButtonProps{Variant: action.Primary}).Clicked() && h.Relaunch != nil {
					h.Relaunch()
				}
			}
		})
	})
}

func (m *Model) toolRow(c *ui.Context, tk *theme.Tokens, key, name string, path *string, inUse string) {
	problem := m.settings.toolErr[key]
	upgradeable := key == "claude" || key == "codex" || key == "antigravity"
	ver := m.settings.toolVersions[key]
	upgrading := m.settings.toolUpgrading[key]
	st := m.settings.toolStatus[key]
	bin := effectiveToolBin(*path, inUse)
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			formLabel(c, tk, name)
			if ver != "" {
				ui.Text(c, ver).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
			}
			ui.Spacer(c)
			if upgradeable && bin != "" {
				lbl := locales.ToolUpgrade()
				if upgrading {
					lbl = locales.ToolUpgrading()
				}
				if action.Button(c.Key(itemKey("upgrade:"+key)), lbl, action.ButtonProps{Size: theme.Small}).
					Label(locales.ToolUpgrade() + " " + name).Disabled(upgrading).Clicked() {
					m.startCLIUpgrade(key, name, bin)
				}
			}
		})
		placeholder := inUse
		if placeholder == "" {
			placeholder = locales.SettingsToolNotFound()
		}
		field.Input(c, path, field.InputProps{Placeholder: placeholder, Invalid: problem != ""}).Label(name)
		switch {
		case problem != "":
			ui.Text(c, problem).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
		case st.err != "":
			ui.Text(c, st.err).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
		case st.ok != "":
			ui.Text(c, st.ok).FontSize(tk.FontSizeSM).TextColor(tk.SuccessText)
		case inUse != "":
			ui.Text(c, locales.SettingsToolInUse(inUse)).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		}
	})
}

// settingsToasts shows what a save or a cleaning left to say.
func (m *Model) settingsToasts(c *ui.Context) {
	if s := m.settings.failure; s != "" {
		feedback.ShowToast(c, feedback.ToastProps{Title: s, Type: feedback.ToastError})
		m.settings.failure = ""
	}
	if s := m.settings.cleanFailure; s != "" {
		feedback.ShowToast(c, feedback.ToastProps{Title: s, Description: m.settings.cleaned, Type: feedback.ToastError})
		m.settings.cleanFailure, m.settings.cleaned = "", ""
	}
	if s := m.settings.cleaned; s != "" {
		feedback.ShowToast(c, feedback.ToastProps{Title: s, Type: feedback.ToastSuccess})
		m.settings.cleaned = ""
	}
}

func settingsSection(c *ui.Context, tk *theme.Tokens, title string, body func()) {
	ui.Column(c).Gap(12).Padding(16).Radius(tk.BorderRadiusLG).Border(1, tk.BorderSecondary).Children(func() {
		ui.Text(c, title).FontWeight(600).TextColor(tk.Text)
		body()
	})
}

// settingRow puts a setting's name and description beside its control.
func settingRow(c *ui.Context, tk *theme.Tokens, label, desc string, control func()) {
	ui.Row(c).Gap(16).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, label).TextColor(tk.Text)
			if desc != "" {
				ui.Text(c, desc).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
			}
		})
		control()
	})
}

func switchRow(c *ui.Context, tk *theme.Tokens, on *bool, label, desc string) {
	settingRow(c, tk, label, desc, func() {
		choice.Switch(c, on, choice.SwitchProps{}).Label(label)
	})
}

// permissionRow chooses how freely the new sessions of an agent work.
func permissionRow(c *ui.Context, tk *theme.Tokens, perm *agent.Permission, p agent.Provider, label string) {
	settingRow(c, tk, label, "", func() {
		chosen := string(agent.FitPermission(p, *perm))
		ui.Box(c.Key(permissionKey(p))).Width(200).Children(func() {
			picker(c, &chosen, permissionOptions(p), pickerProps{Filled: true}).Label(label)
		})
		*perm = agent.Permission(chosen)
	})
}
