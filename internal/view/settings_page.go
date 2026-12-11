package view

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

const (
	settingsWidth     = 720
	settingsNavWidth  = 208
	settingsTabAll    = ""
	settingsTabGen    = "general"
	settingsTabLook   = "appearance"
	settingsTabAgents = "agents"
	settingsTabSess   = "sessions"
	settingsTabAuto   = "automation"
	settingsTabRemote = "remote"
	settingsTabStore  = "storage"
	settingsTabAbout  = "about"
)

type settingsNavKey string

// settingsPage shows the settings in a clean 2-pane layout (fixed left category
// navigation + search filter on the left, scrollable section cards on the right).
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
	type navCat struct {
		id       string
		icon     *ui.SVG
		label    string
		keywords string
	}
	cats := []navCat{
		{settingsTabAll, lucide.LayoutGrid(), locales.SettingsNavAll(), ""},
		{settingsTabGen, lucide.SlidersHorizontal(), locales.SettingsNavGeneral(), "general language editor git 常规 语言 编辑器"},
		{settingsTabLook, lucide.Palette(), locales.SettingsNavAppearance(), "appearance theme dark light color mode density font size 外观 主题 深色 浅色 字体 密度"},
		{settingsTabAgents, lucide.Bot(), locales.SettingsNavAgents(), "agents accounts claude codex antigravity cli acp multi account 引擎 账号"},
		{settingsTabSess, lucide.MessageSquare(), locales.SettingsNavSessions(), "sessions permissions routing budget notifications worktree 会话 权限 路由 通知"},
		{settingsTabAuto, lucide.Globe(), locales.SettingsNavAutomation(), "automation claude chrome browser computer use mcp 浏览器 桌面控制"},
		{settingsTabRemote, lucide.Radio(), locales.SettingsNavRemote(), "remote bridge qr webhook slack feishu dingtalk channel secret allowed senders 远程 飞书 钉钉 通道"},
		{settingsTabStore, lucide.Archive(), locales.SettingsNavStorage(), "archived worktrees clean storage 归档 清理"},
		{settingsTabAbout, lucide.Info(), locales.SettingsNavAbout(), "about version update changelog 关于 版本 更新"},
	}

	q := strings.ToLower(strings.TrimSpace(m.settings.searchQuery))
	showCat := func(id, kw string) bool {
		if q != "" {
			return strings.Contains(strings.ToLower(kw), q)
		}
		return m.settings.activeTab == settingsTabAll || m.settings.activeTab == id
	}

	ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Margin(0, 8, 8, 0).
		Radius(tk.BorderRadiusLG).Background(tk.BgContainer).Border(1, edge).Clip().
		Children(func() {
			// Header bar.
			ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Padding(10, 16, 10, 12).Children(func() {
				if action.ActionIcon(c, lucide.ArrowLeft(), small(locales.SettingsBack())).Clicked() {
					m.CloseSettings()
				}
				ui.Text(c, locales.SettingsTitle()).FontSize(tk.FontSizeLG).FontWeight(600).TextColor(tk.Text)
				ui.Spacer(c)
				ui.Box(c).Width(240).Children(func() {
					field.Input(c.Key(settingsNavKey("search")), &m.settings.searchQuery, field.InputProps{
						Size:        theme.Small,
						Placeholder: locales.SettingsSearchPlaceholder(),
					}).Label(locales.SettingsSearchPlaceholder())
				})
			})
			ui.Box(c).Height(1).Background(tk.BorderSecondary)

			// 2-pane body: fixed left category nav + scrollable settings content.
			// Each scroll view lives inside its own Column so Grow(1).Basis(0)
			// constrains its vertical viewport height rather than expanding to
			// content height inside the horizontal Row.
			ui.Row(c).Grow(1).Basis(0).MinHeight(0).AlignItems(ui.Stretch).Clip().Children(func() {
				// Left category sidebar.
				ui.Column(c).Width(settingsNavWidth).MinHeight(0).Shrink(0).
					Background(tk.FillQuaternary).Clip().Children(func() {
					ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Padding(10, 8).Gap(3).Children(func() {
						for _, cat := range cats {
							active := q == "" && m.settings.activeTab == cat.id
							btn := ui.ButtonBase(c.Key(settingsNavKey("cat:"+cat.id))).Label(cat.label).
								Row().FillWidth().Height(30).Padding(0, 10).Gap(8).
								AlignItems(ui.Center).Justify(ui.Start).Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
							if active {
								btn.Background(tk.PrimaryBg)
							} else if btn.Hovered() {
								btn.Background(tk.FillTertiary)
							}
							btn.Children(func() {
								iconCol := tk.TextDescription
								txtCol := tk.TextSecondary
								if active {
									iconCol = tk.Primary
									txtCol = tk.PrimaryText
								}
								ui.Icon(c, cat.icon).FontSize(13).TextColor(iconCol).Shrink(0)
								lbl := ui.Text(c, cat.label).Grow(1).MinWidth(0).FontSize(12.5).TextColor(txtCol).SingleLine()
								if active {
									lbl.FontWeight(600)
								}
							})
							if btn.Clicked() {
								m.settings.activeTab = cat.id
								m.settings.searchQuery = ""
							}
						}
					})
				})
				ui.Box(c).Width(1).Background(tk.BorderSecondary)

				// Right scrollable content pane.
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Clip().Children(func() {
					ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Padding(12, 24, 24, 24).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Width(settingsWidth).MaxWidthPercent(100).Gap(12).Children(func() {
							if showCat(settingsTabGen, cats[1].keywords+" "+locales.SettingsGeneral()) {
								m.generalSettings(c, tk)
							}
							if showCat(settingsTabLook, cats[2].keywords+" "+locales.SettingsAppearance()) {
								m.appearanceSettings(c, tk)
							}
							if showCat(settingsTabAgents, cats[3].keywords+" "+locales.SettingsAgentsTitle()+" "+locales.AccountsTitle()) {
								m.agentsSettings(c, tk)
								m.accountsSettings(c, tk)
							}
							if showCat(settingsTabSess, cats[4].keywords+" "+locales.SettingsNewSessions()) {
								m.choiceSettings(c, tk)
							}
							if showCat(settingsTabStore, cats[7].keywords+" "+locales.SettingsNavStorage()) {
								m.archivedSettings(c, tk)
								m.worktreeSettings(c, tk)
							}
							if showCat(settingsTabAuto, cats[5].keywords+" "+locales.SettingsAutomationTitle()) {
								m.automationSettings(c, tk)
							}
							if showCat(settingsTabRemote, cats[6].keywords+" "+locales.SettingsRemoteTitle()+" "+locales.SettingsRemoteChannelsTitle()) {
								m.remoteSettings(c, tk)
							}
							if showCat(settingsTabAbout, cats[8].keywords+" "+locales.SettingsAbout()) {
								m.aboutSettings(c, tk)
							}
						})
					})
				})
			})
		})
	m.cleanDialog(c)
}

func (m *Model) generalSettings(c *ui.Context, tk *theme.Tokens) {
	h := m.settings.hooks
	settingsSection(c, tk, locales.SettingsGeneral(), func() {
		settingRow(c, tk, locales.SettingsLanguage(), locales.SettingsLanguageDesc(), func() {
			before := m.settings.language
			ui.Box(c).Width(200).Children(func() {
				field.Select(c, &m.settings.language, field.SelectProps{Options: languageOptions()}).Label(locales.SettingsLanguage())
			})
			m.chooseLanguage(before)
		})
		cur := h.Store.Get()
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
		ui.Box(c).Height(1).Background(tk.BorderSecondary)
		m.toolRow(c, tk, "git", "Git", &m.settings.tools.Git, h.InUse.Git)
		if m.settings.tools.Git != cur.Tools.Git || m.settings.toolErr["git"] != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if action.Button(c.Key(itemKey("save-git")), locales.SettingsToolSave(), action.ButtonProps{Size: theme.Small}).Clicked() {
					m.saveTools()
				}
			})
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

// choiceSettings keeps global New Sessions defaults, quota-aware routing, and
// notification switches. Per-agent permissions and child models live inside
// each agent card under AI Agents.
func (m *Model) choiceSettings(c *ui.Context, tk *theme.Tokens) {
	cur := m.settings.hooks.Store.Get()
	next := cur.Clone()
	settingsSection(c, tk, locales.SettingsNewSessions(), func() {
		switchRow(c, tk, &next.Worktree, locales.SettingsWorktree(), locales.SettingsWorktreeDesc())
		ui.Text(c, locales.SettingsNewSessionsAgentHint()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		ui.Box(c).Height(1).Background(tk.BorderSecondary)
		m.routingSettingsBlock(c, tk, &next.Routing)
	})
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

func (m *Model) routingSettingsBlock(c *ui.Context, tk *theme.Tokens, rt *config.RoutingSettings) {
	ui.Column(c).Gap(10).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, locales.SettingsRoutingTitle()).FontSize(13).FontWeight(600).TextColor(tk.Text)
			ui.Text(c, locales.SettingsRoutingDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		})
		switchRow(c, tk, &rt.AutoFallback, locales.SettingsRoutingAutoFallback(), "")

		// Ordered fallback chain across all active providers.
		var active []agent.Provider
		if m.core != nil {
			active = m.core.Providers()
		}
		order := rt.EffectiveOrder(active)
		if len(order) > 1 {
			ui.Column(c).Gap(6).Children(func() {
				formLabel(c, tk, locales.SettingsRoutingOrder())
				ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					for i, p := range order {
						ui.Row(c.Key(itemKey("rt-ord:"+string(p)))).Gap(4).Padding(4, 6, 4, 8).
							Radius(tk.BorderRadiusSM).Border(1, tk.BorderSecondary).Background(tk.BgElevated).
							AlignItems(ui.Center).Children(func() {
							ui.Text(c, strconv.Itoa(i+1)+".").Font("monospace").FontSize(11).TextColor(tk.TextQuaternary)
							providerAvatar(c, tk, p, agent.StatusIdle, 16)
							ui.Text(c, providerName(p)).FontSize(12).FontWeight(500).TextColor(tk.Text)
							if i > 0 {
								if action.ActionIcon(c.Key(itemKey("rt-up:"+string(p))), lucide.ChevronLeft(), small(locales.SettingsRoutingMoveUp())).
									Label(locales.SettingsRoutingMoveUp() + " " + providerName(p)).Clicked() {
									nextOrder := append([]agent.Provider(nil), order...)
									nextOrder[i-1], nextOrder[i] = nextOrder[i], nextOrder[i-1]
									rt.FallbackOrder = nextOrder
								}
							}
							if i < len(order)-1 {
								if action.ActionIcon(c.Key(itemKey("rt-dn:"+string(p))), lucide.ChevronRight(), small(locales.SettingsRoutingMoveDown())).
									Label(locales.SettingsRoutingMoveDown() + " " + providerName(p)).Clicked() {
									nextOrder := append([]agent.Provider(nil), order...)
									nextOrder[i+1], nextOrder[i] = nextOrder[i], nextOrder[i+1]
									rt.FallbackOrder = nextOrder
								}
							}
						})
					}
				})
			})
		}

		// Threshold selects: switch headroom % + background reserve %.
		minStr := strconv.Itoa(rt.Normalized().MinHeadroomPercent)
		bgStr := strconv.Itoa(rt.Normalized().BackgroundReservePercent)
		ui.Row(c).Gap(10).Children(func() {
			ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsRoutingMinHeadroom())
				field.Select(c.Key(itemKey("rt-min")), &minStr, field.SelectProps{
					Size: theme.Small,
					Options: []field.SelectOption{
						{Value: "5", Label: "5%"},
						{Value: "10", Label: "10%"},
						{Value: "15", Label: "15%"},
						{Value: "20", Label: "20%"},
					},
				}).Label(locales.SettingsRoutingMinHeadroom())
			})
			ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsRoutingBgReserve())
				field.Select(c.Key(itemKey("rt-bg")), &bgStr, field.SelectProps{
					Size: theme.Small,
					Options: []field.SelectOption{
						{Value: "10", Label: "10%"},
						{Value: "15", Label: "15%"},
						{Value: "20", Label: "20%"},
						{Value: "30", Label: "30%"},
					},
				}).Label(locales.SettingsRoutingBgReserve())
			})
		})
		if v, err := strconv.Atoi(minStr); err == nil && v != rt.MinHeadroomPercent {
			rt.MinHeadroomPercent = v
			if rt.BackgroundReservePercent < v {
				rt.BackgroundReservePercent = v
			}
		}
		if v, err := strconv.Atoi(bgStr); err == nil && v != rt.BackgroundReservePercent {
			rt.BackgroundReservePercent = v
		}

		// Optional USD guardrails: per-tree cap & daily background budget.
		ui.Row(c).Gap(10).Children(func() {
			ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsRoutingTreeCap())
				field.Input(c.Key(itemKey("rt-tree-cap")), &m.settings.routingTreeCapText, field.InputProps{
					Size:        theme.Small,
					Placeholder: "0",
				}).Label(locales.SettingsRoutingTreeCap())
			})
			ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsRoutingDailyCap())
				field.Input(c.Key(itemKey("rt-daily-cap")), &m.settings.routingDailyCapText, field.InputProps{
					Size:        theme.Small,
					Placeholder: "0",
				}).Label(locales.SettingsRoutingDailyCap())
			})
		})
		if v, ok := parseBudgetInput(m.settings.routingTreeCapText); ok && v != rt.TreeMaxCostUSD {
			rt.TreeMaxCostUSD = v
		}
		if v, ok := parseBudgetInput(m.settings.routingDailyCapText); ok && v != rt.DailyBudgetUSD {
			rt.DailyBudgetUSD = v
		}
	})
}

func formatBudgetInput(v float64) string {
	if v <= 0 {
		return ""
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func parseBudgetInput(raw string) (float64, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "$"))
	if s == "" {
		return 0, true
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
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

func (m *Model) toolRow(c *ui.Context, tk *theme.Tokens, key, name string, path *string, inUse string) {
	problem := m.settings.toolErr[key]
	st := m.settings.toolStatus[key]
	ui.Column(c).Gap(4).Children(func() {
		formLabel(c, tk, name)
		placeholder := inUse
		if placeholder == "" {
			placeholder = locales.SettingsToolNotFound()
		}
		field.Input(c, path, field.InputProps{Size: theme.Small, Placeholder: placeholder, Invalid: problem != ""}).Label(name)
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
	ui.Column(c).Gap(10).Padding(14).Radius(tk.BorderRadiusLG).Border(1, tk.BorderSecondary).Children(func() {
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
