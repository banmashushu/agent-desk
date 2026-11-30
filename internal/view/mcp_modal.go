package view

import (
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

type mcpModalKey string

type mcpManagerState struct {
	open      bool
	store     config.MCPStore
	byEngine  map[agent.Provider][]config.MCPServerEntry
	filter    int // 0=All, 1=Claude, 2=Codex, 3=Antigravity
	adding    bool
	name      string
	command   string
	argsText  string
	url       string
	envText   string
	targets   map[agent.Provider]bool
	problem   string
	box       modalBoxSize
}

func (m *Model) mcpStore() config.MCPStore {
	if m.mcpMgr.store.ClaudePath != "" || m.mcpMgr.store.CodexPath != "" || m.mcpMgr.store.AntigravityPath != "" {
		return m.mcpMgr.store
	}
	return config.DefaultMCPStore(m.home)
}

// OpenMCPManager opens the 3-engine MCP Server Manager modal and refreshes
// configured servers from Claude, Codex, and Antigravity config files.
func (m *Model) OpenMCPManager() {
	m.mcpMgr.open = true
	m.mcpMgr.problem = ""
	if m.mcpMgr.targets == nil {
		m.mcpMgr.targets = map[agent.Provider]bool{
			agent.Claude:      true,
			agent.Codex:       true,
			agent.Antigravity: true,
		}
	}
	m.reloadMCPConfigs()
}

func (m *Model) reloadMCPConfigs() {
	m.mcpMgr.byEngine = m.mcpStore().LoadAll()
}

func (m *Model) mcpModal(c *ui.Context, tk *theme.Tokens) {
	if !m.mcpMgr.open {
		closedDialog(c, &m.mcpMgr.open)
		return
	}
	width, height := m.mcpMgr.box.resolve(c, 880, 580)
	feedback.Modal(c, &m.mcpMgr.open, feedback.ModalProps{
		Title:    locales.McpManagerTitle(),
		Width:    width,
		NoFooter: true,
	}, func() {
		m.mcpMgr.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(10).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, locales.McpManagerDesc()).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextDescription)
					if action.ActionIcon(c, lucide.RefreshCw(), small(locales.QuotaRefresh())).Label(locales.QuotaRefresh()).Clicked() {
						m.reloadMCPConfigs()
					}
					addVar := action.Primary
					if m.mcpMgr.adding {
						addVar = 0
					}
					if action.Button(c, locales.McpAddTitle(), action.ButtonProps{Size: theme.Small, Variant: addVar}).Shrink(0).Clicked() {
						m.mcpMgr.adding = !m.mcpMgr.adding
						m.mcpMgr.problem = ""
					}
				})

				// Filter tabs: All / Claude / Codex / Antigravity.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					tabs := []string{locales.SidebarFilterAll(), "Claude", "Codex", "Antigravity"}
					for i, label := range tabs {
						v := action.ButtonVariant(0)
						if m.mcpMgr.filter == i {
							v = action.Primary
						}
						if action.Button(c.Key(mcpModalKey("tab:"+label)), label, action.ButtonProps{Size: theme.Small, Variant: v}).Clicked() {
							m.mcpMgr.filter = i
						}
					}
				})

				// Collapsible Add MCP server form.
				if m.mcpMgr.adding {
					m.mcpAddForm(c, tk)
				}

				// Server list across engines with cross-engine sync buttons.
				rows := m.mergedMCPRows()
				if len(rows) == 0 {
					ui.Column(c).Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).
						Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
						ui.Text(c, locales.McpEmpty()).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
					})
					return
				}

				ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(8).Children(func() {
					for _, r := range rows {
						m.mcpServerCard(c, tk, r)
					}
				})
			})
		})
	})
}

type mergedMCPServer struct {
	name      string
	canonical config.MCPServerEntry
	present   map[agent.Provider]config.MCPServerEntry
}

func (m *Model) mergedMCPRows() []mergedMCPServer {
	allProviders := []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
	filterProvider := agent.Provider("")
	switch m.mcpMgr.filter {
	case 1:
		filterProvider = agent.Claude
	case 2:
		filterProvider = agent.Codex
	case 3:
		filterProvider = agent.Antigravity
	}
	byName := map[string]*mergedMCPServer{}
	for _, p := range allProviders {
		for _, e := range m.mcpMgr.byEngine[p] {
			cur, ok := byName[e.Name]
			if !ok {
				cur = &mergedMCPServer{
					name:      e.Name,
					canonical: e,
					present:   map[agent.Provider]config.MCPServerEntry{},
				}
				byName[e.Name] = cur
			}
			cur.present[p] = e
		}
	}
	var out []mergedMCPServer
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		r := byName[name]
		if filterProvider != "" {
			if _, ok := r.present[filterProvider]; !ok {
				continue
			}
		}
		out = append(out, *r)
	}
	return out
}

func (m *Model) mcpServerCard(c *ui.Context, tk *theme.Tokens, r mergedMCPServer) {
	allProviders := []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity}
	var missing []agent.Provider
	for _, p := range allProviders {
		if _, ok := r.present[p]; !ok {
			missing = append(missing, p)
		}
	}
	ui.Column(c.Key(mcpModalKey("srv:"+r.name))).Padding(10, 12).Gap(6).Radius(tk.BorderRadius).
		Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Plug()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, r.name).Font("monospace").FontSize(13).FontWeight(600).TextColor(tk.Text).Shrink(0)
			// Engine presence badges.
			for _, p := range allProviders {
				_, ok := r.present[p]
				col := display.TagColor("")
				mark := "✗"
				if ok {
					col = display.TagSuccess
					mark = "✓"
				}
				display.Tag(c, providerName(p)+" "+mark, display.TagProps{Size: theme.Small, Color: col}).Shrink(0)
			}
			ui.Spacer(c)
			if len(missing) > 0 {
				if action.Button(c, locales.McpSyncAll(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
					Label(locales.McpSyncAll()+" "+r.name).Shrink(0).Clicked() {
					m.syncMCPServer(r.canonical, missing)
				}
			}
		})

		// Command / URL preview.
		desc := r.canonical.URL
		if r.canonical.Command != "" {
			desc = r.canonical.Command
			if len(r.canonical.Args) > 0 {
				desc += " " + strings.Join(r.canonical.Args, " ")
			}
		}
		if desc != "" {
			ui.Text(c, desc).Font("monospace").FontSize(11).TextColor(tk.TextSecondary).SingleLine().Selectable()
		}

		// Per-engine sync / delete controls.
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			for _, p := range missing {
				if action.Button(c, locales.McpSyncTo(providerName(p)), action.ButtonProps{Size: theme.Small}).
					Label(locales.McpSyncTo(providerName(p))+" "+r.name).Shrink(0).Clicked() {
					m.syncMCPServer(r.canonical, []agent.Provider{p})
				}
			}
			ui.Spacer(c)
			for _, p := range allProviders {
				if _, ok := r.present[p]; !ok {
					continue
				}
				if action.Button(c, "× "+providerName(p), action.ButtonProps{Size: theme.Small}).
					Label("remove " + r.name + " " + string(p)).Shrink(0).Clicked() {
					m.deleteMCPServer(p, r.name)
				}
			}
		})
	})
}

func (m *Model) mcpAddForm(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Padding(10, 12).Gap(8).Radius(tk.BorderRadius).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
		ui.Row(c).Gap(8).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.McpNameLabel())
				field.Input(c, &m.mcpMgr.name, field.InputProps{Size: theme.Small, Placeholder: "context7"}).Label(locales.McpNameLabel())
			})
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.McpCommandLabel())
				field.Input(c, &m.mcpMgr.command, field.InputProps{Size: theme.Small, Placeholder: "npx"}).Label(locales.McpCommandLabel())
			})
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.McpArgsLabel())
				field.Input(c, &m.mcpMgr.argsText, field.InputProps{Size: theme.Small, Placeholder: "-y @upstash/context7-mcp"}).Label(locales.McpArgsLabel())
			})
		})
		ui.Row(c).Gap(8).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.McpURLLabel())
				field.Input(c, &m.mcpMgr.url, field.InputProps{Size: theme.Small, Placeholder: "https://mcp.example.com/sse"}).Label(locales.McpURLLabel())
			})
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.McpEnvLabel())
				field.Input(c, &m.mcpMgr.envText, field.InputProps{Size: theme.Small, Placeholder: "API_KEY=xxx"}).Label(locales.McpEnvLabel())
			})
		})
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
				v := m.mcpMgr.targets[p]
				choice.Checkbox(c.Key(mcpModalKey("tgt:"+string(p))), &v, providerName(p), choice.CheckboxProps{})
				m.mcpMgr.targets[p] = v
			}
			ui.Spacer(c)
			if action.Button(c, locales.McpAddButton(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				m.saveNewMCPServer()
			}
		})
		if m.mcpMgr.problem != "" {
			ui.Text(c, m.mcpMgr.problem).FontSize(12).TextColor(tk.ErrorText)
		}
	})
}

func (m *Model) saveNewMCPServer() {
	entry := config.MCPServerEntry{
		Name:    strings.TrimSpace(m.mcpMgr.name),
		Command: strings.TrimSpace(m.mcpMgr.command),
		Args:    strings.Fields(m.mcpMgr.argsText),
		URL:     strings.TrimSpace(m.mcpMgr.url),
	}
	if strings.TrimSpace(m.mcpMgr.envText) != "" {
		entry.Env = map[string]string{}
		for _, line := range strings.Split(m.mcpMgr.envText, "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.TrimSpace(k) != "" {
				entry.Env[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	var targets []agent.Provider
	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		if m.mcpMgr.targets[p] {
			targets = append(targets, p)
		}
	}
	if entry.Name == "" || (entry.Command == "" && entry.URL == "") || len(targets) == 0 {
		m.mcpMgr.problem = locales.McpSyncFailed()
		return
	}
	m.syncMCPServer(entry, targets)
	if m.mcpMgr.problem == "" {
		m.mcpMgr.name = ""
		m.mcpMgr.command = ""
		m.mcpMgr.argsText = ""
		m.mcpMgr.url = ""
		m.mcpMgr.envText = ""
		m.mcpMgr.adding = false
	}
}

func (m *Model) syncMCPServer(entry config.MCPServerEntry, targets []agent.Provider) {
	st := m.mcpStore()
	var syncedNames []string
	for _, p := range targets {
		if err := st.Upsert(p, entry); err != nil {
			slog.Warn("syncing MCP server failed", "provider", p, "name", entry.Name, "error", err)
			m.mcpMgr.problem = locales.McpSyncFailed()
			return
		}
		syncedNames = append(syncedNames, providerName(p))
	}
	m.mcpMgr.problem = ""
	m.reloadMCPConfigs()
	m.toast(feedback.ToastProps{
		Title: locales.McpSynced(entry.Name, strings.Join(syncedNames, ", ")),
		Type:  feedback.ToastSuccess,
	})
}

func (m *Model) deleteMCPServer(p agent.Provider, name string) {
	if err := m.mcpStore().Delete(p, name); err != nil {
		slog.Warn("deleting MCP server failed", "provider", p, "name", name, "error", err)
		m.toast(feedback.ToastProps{Title: locales.McpSyncFailed(), Type: feedback.ToastError})
		return
	}
	m.reloadMCPConfigs()
	m.toast(feedback.ToastProps{
		Title: locales.McpDeleted(name, providerName(p)),
		Type:  feedback.ToastSuccess,
	})
}
