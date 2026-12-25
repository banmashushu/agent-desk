package view

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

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
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type agentSettingKey string

const agentScanTimeout = 15 * time.Second

func (m *Model) refreshDiscoveredAgents() {
	h := m.settings.hooks
	if h == nil || h.Agents.List == nil {
		return
	}
	m.settings.discoveredAgents = h.Agents.List()
}

func (m *Model) runAgentOp(work func() func()) {
	if m.post == nil {
		if apply := work(); apply != nil {
			apply()
		}
		return
	}
	post := m.post
	m.background(func() {
		if apply := work(); apply != nil {
			post(apply)
		}
	})
}

func (m *Model) rescanDiscoveredAgents() {
	h := m.settings.hooks
	if h == nil || h.Agents.Rescan == nil || m.settings.agentsScanning {
		return
	}
	m.settings.agentsScanning = true
	rescan := h.Agents.Rescan
	m.runAgentOp(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentScanTimeout)
		defer cancel()
		list, added := rescan(ctx)
		return func() {
			m.settings.agentsScanning = false
			m.settings.discoveredAgents = list
			msg := locales.SettingsAgentsRescanUpToDate(strconv.Itoa(len(list)))
			if added > 0 {
				msg = locales.SettingsAgentsRescanFound(strconv.Itoa(len(list)), strconv.Itoa(added))
			}
			m.toasts = append(m.toasts, feedback.ToastProps{Title: msg, Type: feedback.ToastSuccess})
		}
	})
}

func (m *Model) toggleDiscoveredAgent(id agent.Provider, enabled bool) {
	h := m.settings.hooks
	if h == nil || h.Agents.Toggle == nil {
		return
	}
	// Update optimistically so the switch responds immediately.
	if id.BuiltIn() {
		if m.settings.builtInDisabled == nil {
			m.settings.builtInDisabled = map[agent.Provider]bool{}
		}
		if enabled {
			delete(m.settings.builtInDisabled, id)
		} else {
			m.settings.builtInDisabled[id] = true
		}
	} else {
		for i := range m.settings.discoveredAgents {
			if m.settings.discoveredAgents[i].ID == id {
				m.settings.discoveredAgents[i].Enabled = enabled
				break
			}
		}
	}
	toggle := h.Agents.Toggle
	m.runAgentOp(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentScanTimeout)
		defer cancel()
		list, err := toggle(ctx, id, enabled)
		return func() {
			if !id.BuiltIn() {
				m.settings.discoveredAgents = list
			} else if info, ok := agent.LookupProviderInfo(id); ok {
				if info.Enabled {
					delete(m.settings.builtInDisabled, id)
				} else {
					m.settings.builtInDisabled[id] = true
				}
			}
			if err != nil {
				m.settings.failure = err.Error()
			}
		}
	})
}

func (m *Model) testDiscoveredAgent(id agent.Provider) {
	h := m.settings.hooks
	if h == nil || h.Agents.Test == nil {
		return
	}
	if m.settings.agentsTesting == nil {
		m.settings.agentsTesting = map[agent.Provider]bool{}
	}
	if m.settings.agentsTesting[id] {
		return
	}
	m.settings.agentsTesting[id] = true
	testFn := h.Agents.Test
	m.runAgentOp(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		detail, err := testFn(ctx, id)
		return func() {
			delete(m.settings.agentsTesting, id)
			if m.settings.agentsTestRes == nil {
				m.settings.agentsTestRes = map[agent.Provider]agentTestResult{}
			}
			if err != nil {
				m.settings.agentsTestRes[id] = agentTestResult{
					ok:  false,
					msg: locales.SettingsAgentsTestFailed(err.Error()),
				}
				return
			}
			m.settings.agentsTestRes[id] = agentTestResult{
				ok:  true,
				msg: locales.SettingsAgentsTestOk(detail),
			}
		}
	})
}

func (m *Model) submitCustomAgentForm() {
	h := m.settings.hooks
	if h == nil || h.Agents.Save == nil {
		return
	}
	id := agent.Provider(strings.ToLower(strings.TrimSpace(m.settings.agentFormID)))
	name := strings.TrimSpace(m.settings.agentFormName)
	bin := strings.TrimSpace(m.settings.agentFormBinary)
	if !id.Valid() || id.BuiltIn() || bin == "" {
		m.settings.agentFormErr = locales.SettingsAgentsValidation()
		return
	}
	proto := agent.Protocol(strings.TrimSpace(m.settings.agentFormProto))
	if !proto.Valid() {
		proto = agent.ProtocolAuto
	}
	var args []string
	if raw := strings.TrimSpace(m.settings.agentFormArgs); raw != "" {
		args = strings.Fields(raw)
	}
	if name == "" {
		name = agent.ProviderDisplayName(id)
	}
	ca := config.CustomAgent{
		ID:       id,
		Name:     name,
		Binary:   bin,
		Protocol: proto,
		Args:     args,
		Enabled:  true,
	}
	m.settings.agentFormErr = ""
	saveFn := h.Agents.Save
	m.runAgentOp(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentScanTimeout)
		defer cancel()
		list, err := saveFn(ctx, ca)
		return func() {
			if err != nil {
				m.settings.agentFormErr = err.Error()
				return
			}
			m.settings.discoveredAgents = list
			m.settings.agentFormOpen = false
			m.settings.agentFormID = ""
			m.settings.agentFormName = ""
			m.settings.agentFormBinary = ""
			m.settings.agentFormProto = string(agent.ProtocolAuto)
			m.settings.agentFormArgs = ""
			m.toasts = append(m.toasts, feedback.ToastProps{
				Title: locales.SettingsAgentsSaved(name),
				Type:  feedback.ToastSuccess,
			})
		}
	})
}

func (m *Model) removeCustomAgent(id agent.Provider, name string) {
	h := m.settings.hooks
	if h == nil || h.Agents.Delete == nil {
		return
	}
	delFn := h.Agents.Delete
	m.runAgentOp(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentScanTimeout)
		defer cancel()
		list, err := delFn(ctx, id)
		return func() {
			if err != nil {
				m.settings.failure = err.Error()
				return
			}
			m.settings.discoveredAgents = list
			delete(m.settings.agentsTestRes, id)
			delete(m.settings.expandedAgents, id)
			m.toasts = append(m.toasts, feedback.ToastProps{
				Title: locales.SettingsAgentsDeleted(name),
				Type:  feedback.ToastSuccess,
			})
		}
	})
}

type unifiedAgentItem struct {
	info      agent.ProviderInfo
	installed bool
	inUse     string
	toolKey   string
	toolPath  *string
}

func (m *Model) unifiedAgentList() (installed []unifiedAgentItem, notInstalled []unifiedAgentItem) {
	h := m.settings.hooks
	var activeCore []agent.Provider
	if m.core != nil {
		activeCore = m.core.Providers()
	}
	seen := map[agent.Provider]bool{}

	// 1. Built-in engines: installed/active ones join the primary cards; missing
	// ones collapse neatly into the "Not installed" drawer.
	builtIns := []struct {
		id    agent.Provider
		name  string
		proto agent.Protocol
		key   string
		path  *string
		inUse string
		hint  string
	}{
		{agent.Claude, "Claude", agent.ProtocolClaude, "claude", &m.settings.tools.Claude, h.InUse.Claude, "npm i -g @anthropic-ai/claude-code"},
		{agent.Codex, "Codex", agent.ProtocolCodex, "codex", &m.settings.tools.Codex, h.InUse.Codex, "npm i -g @openai/codex"},
		{agent.Antigravity, "Antigravity", agent.ProtocolACP, "antigravity", &m.settings.tools.Antigravity, h.InUse.Antigravity, "agy"},
	}
	for _, b := range builtIns {
		seen[b.id] = true
		bin := effectiveToolBin(*b.path, b.inUse)
		isCore := slices.Contains(activeCore, b.id)
		enabled := !m.settings.builtInDisabled[b.id]
		hasInstalled := bin != "" || isCore || m.settings.toolErr[b.key] != "" || m.settings.toolStatus[b.key].ok != "" || m.settings.toolStatus[b.key].err != ""
		info := agent.ProviderInfo{
			ID:          b.id,
			Name:        b.name,
			Protocol:    b.proto,
			Binary:      bin,
			BuiltIn:     true,
			Enabled:     enabled,
			InstallHint: b.hint,
			Caps:        agent.CapabilitiesFor(b.id),
		}
		item := unifiedAgentItem{
			info:      info,
			installed: hasInstalled,
			inUse:     b.inUse,
			toolKey:   b.key,
			toolPath:  b.path,
		}
		if hasInstalled {
			installed = append(installed, item)
		} else {
			notInstalled = append(notInstalled, item)
		}
	}

	// 2. Auto-discovered and user-configured custom agents.
	for _, info := range m.settings.discoveredAgents {
		if info.ID == "" || seen[info.ID] {
			continue
		}
		seen[info.ID] = true
		installed = append(installed, unifiedAgentItem{
			info:      info,
			installed: true,
			inUse:     info.Binary,
		})
	}

	// 3. Any additional provider already registered on core (e.g. test fixtures).
	for _, p := range activeCore {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		info, ok := agent.LookupProviderInfo(p)
		if !ok {
			info = agent.ProviderInfo{
				ID:       p,
				Name:     providerName(p),
				Protocol: agent.ProtocolACP,
				Enabled:  true,
			}
		}
		installed = append(installed, unifiedAgentItem{
			info:      info,
			installed: true,
			inUse:     info.Binary,
		})
	}
	return installed, notInstalled
}

func (m *Model) agentsSettings(c *ui.Context, tk *theme.Tokens) {
	h := m.settings.hooks
	if h == nil || h.Store == nil {
		return
	}
	cur := h.Store.Get()
	next := cur.Clone()
	installed, notInstalled := m.unifiedAgentList()

	settingsSection(c, tk, locales.SettingsAgentsTitle(), func() {
		ui.Text(c, locales.SettingsAgentsDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)

		// Header toolbar: Rescan + Add Custom Agent + Upgrade All + Restart hint.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			if h.Agents.Rescan != nil {
				lbl := locales.SettingsAgentsRescan()
				if m.settings.agentsScanning {
					lbl = locales.SettingsAgentsRescanning()
				}
				if action.Button(c, lbl, action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Primary,
				}).Disabled(m.settings.agentsScanning).Clicked() {
					m.rescanDiscoveredAgents()
				}
			}
			if h.Agents.Save != nil {
				lbl := locales.SettingsAgentsAdd()
				if m.settings.agentFormOpen {
					lbl = locales.SettingsAgentsCancel()
				}
				if action.Button(c, lbl, action.ButtonProps{Size: theme.Small}).Clicked() {
					m.settings.agentFormOpen = !m.settings.agentFormOpen
					m.settings.agentFormErr = ""
					if m.settings.agentFormOpen && m.settings.agentFormProto == "" {
						m.settings.agentFormProto = string(agent.ProtocolAuto)
					}
				}
			}
			if m.hasInstalledCLI() {
				chkLbl := locales.ToolCheckUpdates()
				if m.settings.toolChecking {
					chkLbl = locales.ToolCheckingUpdates()
				}
				if action.Button(c.Key(itemKey("check-cli-updates")), chkLbl, action.ButtonProps{Size: theme.Small}).
					Disabled(m.settings.toolChecking || m.anyCLIUpgrading()).Clicked() {
					m.checkCLIUpdates()
				}
			}
			if n := m.upgradeableCLICount(); n > 0 {
				anyBusy := m.anyCLIUpgrading()
				lbl := locales.ToolUpgradeAllCount(strconv.Itoa(n))
				if anyBusy {
					lbl = locales.ToolUpgrading()
				}
				if action.Button(c, lbl, action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
					Label(locales.ToolUpgradeAll()).Disabled(anyBusy).Clicked() {
					m.upgradeAllCLIs()
				}
			}
			if m.needsRestart() {
				ui.Spacer(c)
				ui.Text(c, locales.SettingsRestartHint()).FontSize(tk.FontSizeSM).TextColor(tk.WarningText)
				if action.Button(c, locales.SettingsRestart(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() && h.Relaunch != nil {
					h.Relaunch()
				}
			}
		})

		// Primary cards: all installed / discovered / custom agents.
		if len(installed) == 0 {
			ui.Text(c, locales.SettingsAgentsEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		} else {
			ui.Column(c).Gap(8).Children(func() {
				for _, item := range installed {
					m.unifiedAgentCard(c, tk, &next, item)
				}
			})
		}

		if m.settings.agentFormOpen {
			m.customAgentForm(c, tk)
		}

		// Dynamic Task Planner (dedicated engine & model for Smart Plans).
		m.plannerSettingsCard(c, tk, &next)

		// Collapsible footer group for uninstalled built-ins so they never clutter
		// active pickers while still letting power users enter a custom binary path.
		if len(notInstalled) > 0 {
			m.uninstalledAgentsDrawer(c, tk, notInstalled)
		}
	})

	if !next.Equal(cur) {
		m.saveChoices(next)
	}
}

func (m *Model) plannerSettingsCard(c *ui.Context, tk *theme.Tokens, next *config.Settings) {
	ui.Column(c.Key(agentSettingKey("planner-card"))).Gap(10).Padding(12, 14).
		Radius(tk.BorderRadius).Background(tk.BgContainer).Border(1, tk.BorderSecondary).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, lucide.Sparkles()).FontSize(14).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, locales.SettingsPlannerTitle()).FontSize(13).FontWeight(600).TextColor(tk.Text)
			})
			ui.Text(c, locales.SettingsPlannerDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		})

		provOpts := []field.SelectOption{
			{Value: "", Label: locales.SettingsPlannerProviderAuto()},
		}
		for _, p := range m.core.Providers() {
			provOpts = append(provOpts, field.SelectOption{Value: string(p), Label: providerName(p)})
		}
		chosenProv := string(next.PlannerProvider)
		if chosenProv != "" {
			found := false
			for _, o := range provOpts {
				if o.Value == chosenProv {
					found = true
					break
				}
			}
			if !found {
				provOpts = append(provOpts, field.SelectOption{Value: chosenProv, Label: providerName(next.PlannerProvider)})
			}
		}
		settingRow(c, tk, locales.SettingsPlannerProvider(), "", func() {
			ui.Box(c.Key(agentSettingKey("planner-prov"))).Width(220).Children(func() {
				picker(c, &chosenProv, pickOptions(provOpts), pickerProps{Filled: true}).Label(locales.SettingsPlannerProvider())
			})
		})
		if agent.Provider(chosenProv) != next.PlannerProvider {
			next.PlannerProvider = agent.Provider(chosenProv)
			next.PlannerModel = ""
		}

		if next.PlannerProvider != "" {
			chosenModel := next.PlannerModel
			settingRow(c, tk, locales.SettingsPlannerModel(), "", func() {
				ui.Box(c.Key(agentSettingKey("planner-model:"+string(next.PlannerProvider)))).Width(220).Children(func() {
					picker(c, &chosenModel, pickOptions(modelOptions(m.core.Models(next.PlannerProvider), chosenModel)), pickerProps{Filled: true}).Label(locales.SettingsPlannerModel())
				})
			})
			if chosenModel != next.PlannerModel {
				next.PlannerModel = chosenModel
			}
		}
	})
}

func (m *Model) unifiedAgentCard(c *ui.Context, tk *theme.Tokens, next *config.Settings, item unifiedAgentItem) {
	h := m.settings.hooks
	a := item.info
	expanded := m.settings.expandedAgents[a.ID]
	testing := m.settings.agentsTesting[a.ID]
	testRes, hasRes := m.settings.agentsTestRes[a.ID]
	ver := m.settings.toolVersions[item.toolKey]
	upgrading := item.toolKey != "" && m.settings.toolUpgrading[item.toolKey]
	upStatus := m.settings.toolStatus[item.toolKey]

	border := tk.BorderSecondary
	if expanded {
		border = tk.PrimaryBorder
	}

	ui.Column(c.Key(agentSettingKey("row:"+string(a.ID)))).Gap(8).Padding(10, 12).
		Radius(tk.BorderRadius).Background(tk.BgElevated).Border(1, border).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			providerAvatar(c, tk, a.ID, agent.StatusIdle, 28)

			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					nameColor := tk.Text
					if !a.Enabled {
						nameColor = tk.TextDescription
					}
					ui.Text(c, a.Name).FontSize(13).FontWeight(600).TextColor(nameColor).SingleLine()
					switch {
					case a.BuiltIn:
						display.Tag(c, locales.SettingsAgentsBuiltInBadge(), display.TagProps{Size: theme.Small}).Shrink(0)
					case a.Custom:
						display.Tag(c, locales.SettingsAgentsCustomBadge(), display.TagProps{
							Size:  theme.Small,
							Color: display.TagProcessing,
						}).Shrink(0)
					case a.AutoFound:
						display.Tag(c, locales.SettingsAgentsAutoBadge(), display.TagProps{
							Size:  theme.Small,
							Color: display.TagSuccess,
						}).Shrink(0)
					}
					display.Tag(c, protocolTagLabel(a.Protocol), display.TagProps{Size: theme.Small}).Shrink(0)
					if ver != "" {
						ui.Text(c, ver).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
						if item.toolKey != "" && m.settings.toolLatest[item.toolKey] != "" {
							if _, avail := m.cliUpdateAvailable(item.toolKey); !avail {
								display.Tag(c, locales.ToolUpToDateBadge(), display.TagProps{
									Size:  theme.Small,
									Color: display.TagSuccess,
								}).Shrink(0)
							}
						}
					}
					if !a.Enabled {
						display.Tag(c, locales.SettingsAgentsStatusDisabled(), display.TagProps{
							Size:  theme.Small,
							Color: display.TagWarning,
						}).Shrink(0)
					}
				})

				// Compact single-line summary: effective permission · default model · child model · binary path.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if a.Enabled {
						permName := permissionName(agent.FitPermission(a.ID, next.Permission(a.ID)))
						ui.Text(c, locales.SettingsAgentsSummaryPerm(permName)).FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
						defLbl := locales.ModelDefault()
						if dm := next.DefaultModels.Get(a.ID); dm != "" {
							defLbl = dm
						}
						ui.Text(c, locales.SettingsAgentsSummaryModel(defLbl)).FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
						if cm := next.ChildModels.Get(a.ID); cm != "" {
							ui.Text(c, locales.SettingsAgentsSummaryChild(cm)).FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
						}
					}
					if a.Binary != "" {
						short := compactBinaryPath(a.Binary)
						if len(a.Args) > 0 {
							short += " " + strings.Join(a.Args, " ")
						}
						full := a.Binary
						if len(a.Args) > 0 {
							full += " " + strings.Join(a.Args, " ")
						}
						pathTxt := ui.Text(c, short).Grow(1).MinWidth(0).Font("monospace").FontSize(11).TextColor(tk.TextQuaternary).SingleLine()
						overlay.Tooltip(c, pathTxt, full, overlay.TooltipProps{})
					}
				})
			})

			// Configure drawer toggle.
			cfgLbl := locales.SettingsAgentsConfigure()
			cfgVar := action.ButtonVariant(0)
			if expanded {
				cfgLbl = locales.SettingsAgentsCollapse()
				cfgVar = action.Primary
			}
			if action.Button(c.Key(agentSettingKey("cfg:"+string(a.ID))), cfgLbl, action.ButtonProps{
				Size:    theme.Small,
				Variant: cfgVar,
			}).Label(locales.SettingsAgentsConfigure() + " " + a.Name).Clicked() {
				if m.settings.expandedAgents == nil {
					m.settings.expandedAgents = map[agent.Provider]bool{}
				}
				m.settings.expandedAgents[a.ID] = !expanded
			}

			if h.Agents.Test != nil && a.Binary != "" {
				lbl := locales.SettingsAgentsTest()
				if testing {
					lbl = locales.SettingsAgentsTesting()
				}
				if action.Button(c.Key(agentSettingKey("test:"+string(a.ID))), lbl, action.ButtonProps{
					Size: theme.Small,
				}).Label(locales.SettingsAgentsTest() + " " + a.Name).Disabled(testing).Clicked() {
					m.testDiscoveredAgent(a.ID)
				}
			}

			if item.toolKey != "" && a.Binary != "" {
				latestVer, avail := m.cliUpdateAvailable(item.toolKey)
				if avail || upgrading {
					lbl := locales.ToolUpgradeTo(latestVer)
					if latestVer == "" {
						lbl = locales.ToolUpgrade()
					}
					if upgrading {
						lbl = locales.ToolUpgrading()
					}
					if action.Button(c.Key(itemKey("upgrade:"+item.toolKey)), lbl, action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Label(locales.ToolUpgrade() + " " + a.Name).Disabled(upgrading).Clicked() {
						m.startCLIUpgrade(item.toolKey, a.Name, a.Binary)
					}
					if upgrading {
						if action.Button(c.Key(itemKey("upgrade-cancel:"+item.toolKey)), locales.SettingsAgentsCancel(), action.ButtonProps{
							Size: theme.Small,
						}).Label(locales.SettingsAgentsCancel() + " " + a.Name).Clicked() {
							m.cancelCLIUpgrade(item.toolKey)
						}
					}
				}
			}

			if a.Custom && h.Agents.Delete != nil {
				if action.ActionIcon(c.Key(agentSettingKey("del:"+string(a.ID))), lucide.Trash2(), small(locales.SettingsAgentsDelete()+" "+a.Name)).Clicked() {
					m.removeCustomAgent(a.ID, a.Name)
				}
			}

			if h.Agents.Toggle != nil {
				on := a.Enabled
				choice.Switch(c.Key(agentSettingKey("toggle:"+string(a.ID))), &on, choice.SwitchProps{}).Label(a.Name)
				if on != a.Enabled {
					m.toggleDiscoveredAgent(a.ID, on)
				}
			}
		})

		// Status / feedback lines (test result or CLI upgrade result).
		if hasRes {
			col := tk.ErrorText
			if testRes.ok {
				col = tk.SuccessText
			}
			ui.Text(c, testRes.msg).FontSize(11.5).TextColor(col)
		}
		if upStatus.err != "" {
			ui.Text(c, upStatus.err).FontSize(11.5).TextColor(tk.ErrorText)
		} else if upStatus.ok != "" {
			ui.Text(c, upStatus.ok).FontSize(11.5).TextColor(tk.SuccessText)
		}

		// Expandable inline Profile Drawer: Permission + Child Model + Path Override.
		if expanded {
			m.agentProfileDrawer(c, tk, next, item)
		}
	})
}

func (m *Model) agentProfileDrawer(c *ui.Context, tk *theme.Tokens, next *config.Settings, item unifiedAgentItem) {
	a := item.info
	ui.Column(c.Key(agentSettingKey("drawer:"+string(a.ID)))).Gap(10).Padding(10, 12).
		Radius(tk.BorderRadius).Background(tk.BgLayout).Border(1, tk.BorderSecondary).Children(func() {
		// 1. Default New-Session Permission.
		perm := next.Permission(a.ID)
		permissionRow(c, tk, &perm, a.ID, agentPermissionLabel(a.ID))
		if perm != next.Permission(a.ID) {
			next.SetPermission(a.ID, perm)
		}

		// 2. Default Model for new sessions of this agent.
		if a.Enabled {
			m.defaultModelRow(c, tk, &next.DefaultModels, a.ID, agentDefaultModelLabel(a.ID))
		}

		// 3. Child Agent Default Model.
		if a.Enabled && a.Caps.SupportsChildAgent {
			m.childModelRow(c, tk, &next.ChildModels, a.ID, agentChildModelLabel(a.ID))
		}

		// 3. Built-in binary path override (or read-only path + rules summary for discovered/custom).
		if item.toolPath != nil && item.toolKey != "" {
			ui.Box(c).Height(1).Background(tk.BorderSecondary)
			m.toolRow(c, tk, item.toolKey, a.Name, item.toolPath, item.inUse)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if action.Button(c.Key(agentSettingKey("save-path:"+string(a.ID))), locales.SettingsToolSave(), action.ButtonProps{Size: theme.Small}).Clicked() {
					m.saveTools()
				}
				if a.Caps.RulesFile != "" {
					ui.Spacer(c)
					ui.Text(c, a.Caps.RulesFile).Font("monospace").FontSize(11).TextColor(tk.TextQuaternary)
				}
			})
		} else if a.Binary != "" || a.Caps.RulesFile != "" {
			ui.Box(c).Height(1).Background(tk.BorderSecondary)
			ui.Row(c).Gap(12).AlignItems(ui.Center).Wrap().Children(func() {
				if a.Binary != "" {
					full := a.Binary
					if len(a.Args) > 0 {
						full += " " + strings.Join(a.Args, " ")
					}
					ui.Text(c, full).Font("monospace").FontSize(11).TextColor(tk.TextDescription).Grow(1).MinWidth(0).Selectable()
				}
				if a.Caps.RulesFile != "" {
					ui.Text(c, a.Caps.RulesFile).Font("monospace").FontSize(11).TextColor(tk.TextQuaternary).Shrink(0)
				}
			})
		}
	})
}

func (m *Model) uninstalledAgentsDrawer(c *ui.Context, tk *theme.Tokens, items []unifiedAgentItem) {
	chevron := lucide.ChevronRight()
	if m.settings.showUninstalledAgents {
		chevron = lucide.ChevronDown()
	}
	header := ui.ButtonBase(c.Key(agentSettingKey("uninstalled-toggle"))).
		Label(locales.SettingsAgentsNotInstalled(strconv.Itoa(len(items)))).
		FillWidth().Row().Gap(6).Padding(6, 8).AlignItems(ui.Center).
		Radius(tk.BorderRadiusSM).Cursor(ui.CursorPointer)
	if header.Hovered() {
		header.Background(tk.FillQuaternary)
	}
	header.Children(func() {
		ui.Icon(c, chevron).FontSize(13).TextColor(tk.TextDescription).Shrink(0)
		ui.Text(c, locales.SettingsAgentsNotInstalled(strconv.Itoa(len(items)))).FontSize(12).FontWeight(500).TextColor(tk.TextDescription)
	})
	if header.Clicked() {
		m.settings.showUninstalledAgents = !m.settings.showUninstalledAgents
	}
	if !m.settings.showUninstalledAgents {
		return
	}
	ui.Column(c).Gap(8).Padding(10, 12).Radius(tk.BorderRadius).Background(tk.BgLayout).Border(1, tk.BorderSecondary).Children(func() {
		ui.Text(c, locales.SettingsAgentsNotInstalledHint()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		for _, item := range items {
			if item.toolPath != nil && item.toolKey != "" {
				m.toolRow(c, tk, item.toolKey, item.info.Name, item.toolPath, item.inUse)
			}
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if action.Button(c.Key(agentSettingKey("save-uninstalled")), locales.SettingsToolSave(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.saveTools()
			}
		})
	})
}

func (m *Model) customAgentForm(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Gap(10).Padding(12).Radius(tk.BorderRadius).
		Background(tk.BgLayout).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(10).Children(func() {
			ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsAgentsFieldID())
				field.Input(c, &m.settings.agentFormID, field.InputProps{Placeholder: "zcode"}).Label(locales.SettingsAgentsFieldID())
			})
			ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsAgentsFieldName())
				field.Input(c, &m.settings.agentFormName, field.InputProps{Placeholder: "ZCode"}).Label(locales.SettingsAgentsFieldName())
			})
		})
		ui.Row(c).Gap(10).Children(func() {
			ui.Column(c).Grow(1).Basis(0).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsAgentsFieldBinary())
				field.Input(c, &m.settings.agentFormBinary, field.InputProps{Placeholder: "zcode"}).Label(locales.SettingsAgentsFieldBinary())
			})
			ui.Column(c).Width(220).Gap(4).Children(func() {
				formLabel(c, tk, locales.SettingsAgentsFieldProtocol())
				field.Select(c, &m.settings.agentFormProto, field.SelectProps{
					Options: []field.SelectOption{
						{Value: string(agent.ProtocolAuto), Label: locales.SettingsAgentsProtoAuto()},
						{Value: string(agent.ProtocolACP), Label: locales.SettingsAgentsProtoACP()},
						{Value: string(agent.ProtocolClaude), Label: locales.SettingsAgentsProtoClaude()},
						{Value: string(agent.ProtocolCLI), Label: locales.SettingsAgentsProtoCLI()},
					},
				}).Label(locales.SettingsAgentsFieldProtocol())
			})
		})
		ui.Column(c).Gap(4).Children(func() {
			formLabel(c, tk, locales.SettingsAgentsFieldArgs())
			field.Input(c, &m.settings.agentFormArgs, field.InputProps{Placeholder: "--acp  or  --prompt"}).Label(locales.SettingsAgentsFieldArgs())
		})
		if m.settings.agentFormErr != "" {
			ui.Text(c, m.settings.agentFormErr).FontSize(tk.FontSizeSM).TextColor(tk.ErrorText)
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if action.Button(c, locales.SettingsAgentsSave(), action.ButtonProps{
				Size:    theme.Small,
				Variant: action.Primary,
			}).Clicked() {
				m.submitCustomAgentForm()
			}
			if action.Button(c, locales.SettingsAgentsCancel(), action.ButtonProps{
				Size: theme.Small,
			}).Clicked() {
				m.settings.agentFormOpen = false
				m.settings.agentFormErr = ""
			}
		})
	})
}

func protocolTagLabel(p agent.Protocol) string {
	switch p {
	case agent.ProtocolACP:
		return "ACP"
	case agent.ProtocolClaude:
		return "Claude JSON"
	case agent.ProtocolCodex:
		return "Codex"
	default:
		return "CLI"
	}
}

func compactBinaryPath(p string) string {
	base := filepath.Base(p)
	dir := filepath.Base(filepath.Dir(p))
	if dir != "" && dir != "." && dir != "/" {
		return dir + "/" + base
	}
	return base
}
