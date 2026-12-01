package view

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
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

const (
	connectorsTabCloud   = 0
	connectorsTabCatalog = 1
	connectorsTabLocal   = 2

	claudeConnectorsURL = "https://claude.ai/settings/connectors"
)

type mcpModalKey string

type mcpManagerState struct {
	open            bool
	tab             int
	store           config.MCPStore
	connectorLoader func(ctx context.Context) ([]agent.Connector, error)
	codexConnectors []agent.Connector
	loadingCodex    bool
	byEngine        map[agent.Provider][]config.MCPServerEntry
	filter          int // 0=All, 1=Claude, 2=Codex, 3=Antigravity
	adding          bool
	name            string
	command         string
	argsText        string
	url             string
	envText         string
	targets         map[agent.Provider]bool
	problem         string
	box             modalBoxSize
}

// SetConnectorLoader installs an async loader for live Codex connectors
// (queried via Codex app-server's app/list RPC).
func (m *Model) SetConnectorLoader(fn func(ctx context.Context) ([]agent.Connector, error)) {
	m.mcpMgr.connectorLoader = fn
}

func (m *Model) mcpStore() config.MCPStore {
	if m.mcpMgr.store.ClaudePath != "" || m.mcpMgr.store.CodexPath != "" || m.mcpMgr.store.AntigravityPath != "" {
		return m.mcpMgr.store
	}
	return config.DefaultMCPStore(m.home)
}

// OpenMCPManager opens the unified Connectors & MCP Hub modal and refreshes
// live Codex connectors and 3-engine local MCP configurations.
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
	m.reloadCodexConnectors()
}

func (m *Model) reloadMCPConfigs() {
	m.mcpMgr.byEngine = m.mcpStore().LoadAll()
}

func (m *Model) reloadCodexConnectors() {
	loader := m.mcpMgr.connectorLoader
	if loader == nil {
		return
	}
	finish := func(list []agent.Connector, err error) {
		m.mcpMgr.loadingCodex = false
		if err != nil {
			slog.Debug("loading codex connectors failed", "error", err)
			return
		}
		m.mcpMgr.codexConnectors = list
	}
	m.mcpMgr.loadingCodex = true
	if m.post == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		list, err := loader(ctx)
		finish(list, err)
		return
	}
	post := m.post
	m.background(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		list, err := loader(ctx)
		post(func() { finish(list, err) })
	})
}

func (m *Model) mcpModal(c *ui.Context, tk *theme.Tokens) {
	if !m.mcpMgr.open {
		closedDialog(c, &m.mcpMgr.open)
		return
	}
	width, height := m.mcpMgr.box.resolve(c, 920, 620)
	feedback.Modal(c, &m.mcpMgr.open, feedback.ModalProps{
		Title:    locales.McpManagerTitle(),
		Width:    width,
		NoFooter: true,
	}, func() {
		m.mcpMgr.box.resizeChrome(c, tk, width, height, func() {
			ui.Column(c).Fill().Gap(10).Children(func() {
				// Description + top actions.
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, locales.McpManagerDesc()).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.TextDescription)
					if action.ActionIcon(c, lucide.RefreshCw(), small(locales.QuotaRefresh())).Label(locales.QuotaRefresh()).Clicked() {
						m.reloadMCPConfigs()
						m.reloadCodexConnectors()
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

				// Primary tabs: Cloud Connectors | Popular Catalog | Local MCP Sync.
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					topTabs := []struct {
						idx   int
						label string
					}{
						{connectorsTabCloud, locales.ConnectorsTabCloud()},
						{connectorsTabCatalog, locales.ConnectorsTabCatalog()},
						{connectorsTabLocal, locales.ConnectorsTabLocal()},
					}
					for _, tb := range topTabs {
						v := action.ButtonVariant(0)
						if m.mcpMgr.tab == tb.idx {
							v = action.Primary
						}
						if action.Button(c.Key(mcpModalKey("toptab:"+tb.label)), tb.label, action.ButtonProps{Size: theme.Small, Variant: v}).Clicked() {
							m.mcpMgr.tab = tb.idx
						}
					}
				})

				// Collapsible Add / Configure MCP server form (accessible from any tab!).
				if m.mcpMgr.adding {
					m.mcpAddForm(c, tk)
				}

				switch m.mcpMgr.tab {
				case connectorsTabCloud:
					m.connectorsCloudTab(c, tk)
				case connectorsTabCatalog:
					m.connectorsCatalogTab(c, tk)
				default:
					m.connectorsLocalTab(c, tk)
				}
			})
		})
	})
}

func (m *Model) connectorsCloudTab(c *ui.Context, tk *theme.Tokens) {
	claudeConns := m.claudeCloudConnectors()
	ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(12).Children(func() {
		// 1. Codex Apps / Connectors (from live app/list RPC).
		ui.Column(c).Gap(8).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				providerAvatar(c, tk, agent.Codex, agent.StatusIdle, 18)
				ui.Text(c, locales.ConnectorsCodexHeader()).FontSize(13).FontWeight(600).TextColor(tk.Text)
				if m.mcpMgr.loadingCodex {
					display.Tag(c, locales.ConnectorsLoading(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
				}
			})
			if !m.mcpMgr.loadingCodex && len(m.mcpMgr.codexConnectors) == 0 {
				ui.Column(c).Padding(10, 12).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					ui.Text(c, locales.ConnectorsEmptyCodex()).FontSize(12).TextColor(tk.TextDescription)
				})
			} else {
				for i := range m.mcpMgr.codexConnectors {
					m.codexConnectorRow(c, tk, i)
				}
			}
		})

		ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)

		// 2. Claude Cloud Connectors (aggregated from live Claude system/init).
		ui.Column(c).Gap(8).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				providerAvatar(c, tk, agent.Claude, agent.StatusIdle, 18)
				ui.Text(c, locales.ConnectorsClaudeHeader()).Grow(1).FontSize(13).FontWeight(600).TextColor(tk.Text)
				if action.Button(c, locales.ConnectorsManageClaude(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
					_ = mygo.Shell.OpenExternal(claudeConnectorsURL)
				}
			})
			if len(claudeConns) == 0 {
				ui.Column(c).Padding(10, 12).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
					ui.Text(c, locales.ConnectorsEmptyClaude()).FontSize(12).TextColor(tk.TextDescription)
				})
			} else {
				for _, srv := range claudeConns {
					m.claudeConnectorRow(c, tk, srv)
				}
			}
		})
	})
}

func (m *Model) codexConnectorRow(c *ui.Context, tk *theme.Tokens, idx int) {
	conn := &m.mcpMgr.codexConnectors[idx]
	ui.Row(c.Key(mcpModalKey("codex-app:"+conn.ID))).Padding(8, 12).Gap(10).AlignItems(ui.Center).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, conn.Name).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
				if conn.Connected {
					display.Tag(c, locales.ConnectorsConnected(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
				} else {
					display.Tag(c, locales.ConnectorsNotConnected(), display.TagProps{Size: theme.Small}).Shrink(0)
				}
				if conn.Enabled {
					display.Tag(c, locales.ConnectorsEnabled(), display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
				} else {
					display.Tag(c, locales.ConnectorsDisabled(), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
				}
			})
			if conn.Description != "" {
				ui.Text(c, conn.Description).FontSize(11).TextColor(tk.TextDescription).MaxLines(2)
			}
		})
		if !conn.Connected && conn.InstallURL != "" {
			if action.Button(c, locales.ConnectorsConnect(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
				Label(locales.ConnectorsConnect()+" "+conn.ID).Shrink(0).Clicked() {
				_ = mygo.Shell.OpenExternal(conn.InstallURL)
			}
		}
		toggleLabel := locales.ConnectorsEnable()
		if conn.Enabled {
			toggleLabel = locales.ConnectorsDisable()
		}
		if action.Button(c, toggleLabel, action.ButtonProps{Size: theme.Small}).
			Label(toggleLabel+" "+conn.ID).Shrink(0).Clicked() {
			nextEnabled := !conn.Enabled
			if err := m.mcpStore().SetCodexAppEnabled(conn.ID, nextEnabled); err != nil {
				slog.Warn("toggling codex connector failed", "id", conn.ID, "error", err)
				m.toast(feedback.ToastProps{Title: locales.McpSyncFailed(), Type: feedback.ToastError})
			} else {
				conn.Enabled = nextEnabled
				m.toast(feedback.ToastProps{Title: locales.ConnectorsToggled(conn.Name), Type: feedback.ToastSuccess})
			}
		}
	})
}

func (m *Model) claudeConnectorRow(c *ui.Context, tk *theme.Tokens, srv agent.MCPStatus) {
	ui.Row(c.Key(mcpModalKey("claude-conn:"+srv.Name))).Padding(8, 12).Gap(8).AlignItems(ui.Center).
		Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
		ui.Icon(c, lucide.Plug()).FontSize(13).TextColor(tk.Primary).Shrink(0)
		ui.Text(c, srv.Name).Grow(1).MinWidth(0).FontSize(12).FontWeight(500).TextColor(tk.Text).SingleLine()
		if srv.Source != "" {
			display.Tag(c, srv.Source, display.TagProps{Size: theme.Small}).Shrink(0)
		}
		col := display.TagColor("")
		if mcpHealthy(srv.Status) {
			col = display.TagSuccess
		} else if srv.Status == "failed" || srv.Status == "error" {
			col = display.TagError
		}
		if srv.Status != "" {
			display.Tag(c, srv.Status, display.TagProps{Size: theme.Small, Color: col}).Shrink(0)
		}
	})
}

func (m *Model) claudeCloudConnectors() []agent.MCPStatus {
	seen := map[string]agent.MCPStatus{}
	for _, s := range m.sessions {
		if s.Provider != agent.Claude {
			continue
		}
		for _, srv := range s.MCPServers {
			if srv.Name == "" {
				continue
			}
			// Prefer cloud / claude.ai managed connectors, or any live Claude MCP.
			if prev, ok := seen[srv.Name]; !ok || (!mcpHealthy(prev.Status) && mcpHealthy(srv.Status)) {
				seen[srv.Name] = srv
			}
		}
	}
	names := slices.Sorted(maps.Keys(seen))
	out := make([]agent.MCPStatus, 0, len(names))
	for _, n := range names {
		out = append(out, seen[n])
	}
	return out
}

func (m *Model) connectorsCatalogTab(c *ui.Context, tk *theme.Tokens) {
	installed := map[string]int{}
	for _, list := range m.mcpMgr.byEngine {
		for _, e := range list {
			installed[strings.ToLower(e.Name)]++
		}
	}
	templates := config.PopularConnectorTemplates()
	ui.Scroll(c).Grow(1).Basis(0).MinHeight(0).Gap(8).Children(func() {
		for _, tpl := range templates {
			cnt := installed[strings.ToLower(tpl.Entry.Name)]
			ui.Row(c.Key(mcpModalKey("cat:"+tpl.ID))).Padding(10, 12).Gap(10).AlignItems(ui.Center).
				Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, lucide.Plug()).FontSize(13).TextColor(tk.Primary).Shrink(0)
						ui.Text(c, tpl.Name).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
						display.Tag(c, tpl.Category, display.TagProps{Size: theme.Small}).Shrink(0)
						if cnt > 0 {
							display.Tag(c, locales.ConnectorsInstalled(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
						}
					})
					ui.Text(c, tpl.Description).FontSize(12).TextColor(tk.TextDescription)
					endpoint := tpl.Entry.URL
					if tpl.Entry.Command != "" {
						endpoint = tpl.Entry.Command + " " + strings.Join(tpl.Entry.Args, " ")
					}
					ui.Text(c, endpoint).Font("monospace").FontSize(11).TextColor(tk.TextQuaternary).SingleLine()
				})
				if action.Button(c, locales.ConnectorsInstall(), action.ButtonProps{
					Size:    theme.Small,
					Variant: action.Primary,
				}).Label(locales.ConnectorsInstall()+" "+tpl.ID).Shrink(0).Clicked() {
					m.prefillMCPTemplate(tpl)
				}
			})
		}
	})
}

func (m *Model) prefillMCPTemplate(tpl config.ConnectorTemplate) {
	m.mcpMgr.adding = true
	m.mcpMgr.problem = ""
	m.mcpMgr.name = tpl.Entry.Name
	m.mcpMgr.command = tpl.Entry.Command
	m.mcpMgr.argsText = strings.Join(tpl.Entry.Args, " ")
	m.mcpMgr.url = tpl.Entry.URL
	if len(tpl.EnvHints) > 0 {
		lines := make([]string, len(tpl.EnvHints))
		for i, k := range tpl.EnvHints {
			lines[i] = k + "="
		}
		m.mcpMgr.envText = strings.Join(lines, "\n")
	} else {
		m.mcpMgr.envText = ""
	}
	m.mcpMgr.targets = map[agent.Provider]bool{
		agent.Claude:      true,
		agent.Codex:       true,
		agent.Antigravity: true,
	}
}

func (m *Model) connectorsLocalTab(c *ui.Context, tk *theme.Tokens) {
	// Filter sub-tabs: All / Claude / Codex / Antigravity.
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
			if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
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
