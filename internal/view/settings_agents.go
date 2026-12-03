package view

import (
	"context"
	"path/filepath"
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
	for i := range m.settings.discoveredAgents {
		if m.settings.discoveredAgents[i].ID == id {
			m.settings.discoveredAgents[i].Enabled = enabled
			break
		}
	}
	toggle := h.Agents.Toggle
	m.runAgentOp(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentScanTimeout)
		defer cancel()
		list, err := toggle(ctx, id, enabled)
		return func() {
			m.settings.discoveredAgents = list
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
			m.toasts = append(m.toasts, feedback.ToastProps{
				Title: locales.SettingsAgentsDeleted(name),
				Type:  feedback.ToastSuccess,
			})
		}
	})
}

func (m *Model) agentsSettings(c *ui.Context, tk *theme.Tokens) {
	h := m.settings.hooks
	if h == nil || (h.Agents.List == nil && h.Agents.Rescan == nil) {
		return
	}
	settingsSection(c, tk, locales.SettingsAgentsTitle(), func() {
		ui.Text(c, locales.SettingsAgentsDesc()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)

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
		})

		if len(m.settings.discoveredAgents) == 0 {
			ui.Text(c, locales.SettingsAgentsEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
		} else {
			ui.Column(c).Gap(8).Children(func() {
				for _, info := range m.settings.discoveredAgents {
					a := info
					m.discoveredAgentRow(c, tk, a)
				}
			})
		}

		if m.settings.agentFormOpen {
			m.customAgentForm(c, tk)
		}
	})
}

func (m *Model) discoveredAgentRow(c *ui.Context, tk *theme.Tokens, a agent.ProviderInfo) {
	h := m.settings.hooks
	testing := m.settings.agentsTesting[a.ID]
	testRes, hasRes := m.settings.agentsTestRes[a.ID]

	ui.Column(c.Key(agentSettingKey("row:"+string(a.ID)))).Gap(6).Padding(10, 12).
		Radius(tk.BorderRadius).Background(tk.BgElevated).Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			providerAvatar(c, tk, a.ID, agent.StatusIdle, 28)
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, a.Name).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
					if a.Custom {
						display.Tag(c, locales.SettingsAgentsCustomBadge(), display.TagProps{
							Size:  theme.Small,
							Color: display.TagProcessing,
						}).Shrink(0)
					} else if a.AutoFound {
						display.Tag(c, locales.SettingsAgentsAutoBadge(), display.TagProps{
							Size:  theme.Small,
							Color: display.TagSuccess,
						}).Shrink(0)
					}
					display.Tag(c, protocolTagLabel(a.Protocol), display.TagProps{
						Size: theme.Small,
					}).Shrink(0)
				})
				if a.Binary != "" {
					short := compactBinaryPath(a.Binary)
					if len(a.Args) > 0 {
						short += " " + strings.Join(a.Args, " ")
					}
					full := a.Binary
					if len(a.Args) > 0 {
						full += " " + strings.Join(a.Args, " ")
					}
					pathTxt := ui.Text(c, short).Font("monospace").FontSize(11).TextColor(tk.TextDescription).SingleLine()
					overlay.Tooltip(c, pathTxt, full, overlay.TooltipProps{})
				}
			})

			if h.Agents.Test != nil {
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
		if hasRes {
			col := tk.ErrorText
			if testRes.ok {
				col = tk.SuccessText
			}
			ui.Text(c, testRes.msg).FontSize(11.5).TextColor(col)
		}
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
