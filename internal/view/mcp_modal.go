package view

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strconv"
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

	cloudFilterConnected   = 0
	cloudFilterAll         = 1
	cloudFilterUnconnected = 2

	claudeConnectorsURL = "https://claude.ai/settings/connectors"
	mcpOAuthTimeout     = 3 * time.Minute
)

type mcpModalKey string

// MCPOAuthRunner triggers native OAuth browser authentication for a configured
// MCP server on a given provider (e.g. `claude mcp login <name>` or `codex mcp login <name>`).
type MCPOAuthRunner func(ctx context.Context, provider agent.Provider, serverName string) error

// MCPAuthStatus describes the live authentication / connectivity state of an
// MCP server for a specific provider.
type MCPAuthStatus int

const (
	MCPAuthUnknown MCPAuthStatus = iota
	MCPAuthConnected
	MCPAuthNeedsAuth
	MCPAuthFailed
	MCPAuthUnsupported
)

// MCPAuthInfo carries a server's live auth status and optional diagnostic text.
type MCPAuthInfo struct {
	Status      MCPAuthStatus
	Detail      string
	DisplayName string
	IsCloud     bool
}

// MCPAuthStatusLoader probes live OAuth/connection status for one provider's
// configured MCP servers (e.g. `codex mcp list --json` or `claude mcp list`).
type MCPAuthStatusLoader func(ctx context.Context, provider agent.Provider) (map[string]MCPAuthInfo, error)

type mcpOAuthURLCallbackKey struct{}

// WithMCPOAuthURLCallback attaches a callback invoked when the OAuth CLI emits
// an authorization URL so the UI can offer Open/Copy buttons immediately.
func WithMCPOAuthURLCallback(ctx context.Context, fn func(url string)) context.Context {
	return context.WithValue(ctx, mcpOAuthURLCallbackKey{}, fn)
}

// NotifyMCPOAuthURL invokes any OAuth URL callback attached to ctx.
func NotifyMCPOAuthURL(ctx context.Context, authURL string) {
	if fn, ok := ctx.Value(mcpOAuthURLCallbackKey{}).(func(string)); ok && fn != nil {
		fn(authURL)
	}
}

type mcpManagerState struct {
	open            bool
	tab             int
	store           config.MCPStore
	connectorLoader func(ctx context.Context) ([]agent.Connector, error)
	oauthRunner     MCPOAuthRunner
	authLoader      MCPAuthStatusLoader
	authStatus      map[agent.Provider]map[string]MCPAuthInfo
	loadingAuth     map[agent.Provider]bool
	oauthActive     bool
	oauthServer     string
	oauthProvider   agent.Provider
	oauthURL        string
	oauthCancel     context.CancelFunc
	oauthError      string
	codexConnectors []agent.Connector
	loadingCodex    bool
	cloudFilter     int // 0=Connected, 1=All, 2=Unconnected
	cloudQuery      string
	cloudList       ui.ListState
	byEngine        map[agent.Provider][]config.MCPServerEntry
	filter          int // 0=All, 1=Claude, 2=Codex, 3=Antigravity
	adding          bool
	editing         bool // opened on a server: it shows args and env in full, so saving writes them exactly
	// editOrigin is each engine's server as the edit form was opened on it;
	// an engine whose server already is what the form saves is not written.
	editOrigin map[agent.Provider]config.MCPServerEntry
	name       string
	command    string
	argsText   string
	url        string
	envText    string
	targets    map[agent.Provider]bool
	problem    string
	box        modalBoxSize
}

// SetConnectorLoader installs an async loader for live Codex connectors
// (queried via Codex app-server's app/list RPC).
func (m *Model) SetConnectorLoader(fn func(ctx context.Context) ([]agent.Connector, error)) {
	m.mcpMgr.connectorLoader = fn
}

// SetMCPOAuthRunner installs the native CLI OAuth launcher used to authenticate
// remote HTTP/SSE MCP servers in the user's browser.
func (m *Model) SetMCPOAuthRunner(fn MCPOAuthRunner) {
	m.mcpMgr.oauthRunner = fn
}

// SetMCPAuthStatusLoader installs the async probe that checks live OAuth and
// connection status across configured MCP servers.
func (m *Model) SetMCPAuthStatusLoader(fn MCPAuthStatusLoader) {
	m.mcpMgr.authLoader = fn
}

func (m *Model) closeMCPForm() {
	m.mcpMgr.adding = false
	m.mcpMgr.problem = ""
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
	m.mcpMgr.adding = false
	m.mcpMgr.problem = ""
	m.mcpMgr.oauthError = ""
	if m.mcpMgr.targets == nil {
		m.mcpMgr.targets = map[agent.Provider]bool{
			agent.Claude:      true,
			agent.Codex:       true,
			agent.Antigravity: true,
		}
	}
	m.reloadMCPConfigs()
	m.reloadCodexConnectors()
	m.reloadMCPAuthStatus()
}

func (m *Model) reloadMCPConfigs() {
	m.mcpMgr.byEngine = m.mcpStore().LoadAll()
}

func (m *Model) seedMCPAuthFromSessions() {
	if m.mcpMgr.authStatus == nil {
		m.mcpMgr.authStatus = map[agent.Provider]map[string]MCPAuthInfo{}
	}
	for _, s := range m.sessions {
		if len(s.MCPServers) == 0 {
			continue
		}
		pm := m.mcpMgr.authStatus[s.Provider]
		if pm == nil {
			pm = map[string]MCPAuthInfo{}
			m.mcpMgr.authStatus[s.Provider] = pm
		}
		for _, srv := range s.MCPServers {
			key := strings.ToLower(strings.TrimSpace(srv.Name))
			if key == "" {
				continue
			}
			info := mcpAuthInfoFromSessionStatus(srv.Status, srv.Error)
			if info.Status != MCPAuthUnknown {
				pm[key] = info
			}
		}
	}
}

func mcpAuthInfoFromSessionStatus(status, errMsg string) MCPAuthInfo {
	low := strings.ToLower(strings.TrimSpace(status))
	switch {
	case low == "connected" || low == "ready":
		return MCPAuthInfo{Status: MCPAuthConnected, Detail: status}
	case strings.Contains(low, "needs-auth") || strings.Contains(low, "needs_auth") || strings.Contains(low, "not_logged_in") || strings.Contains(low, "unauth"):
		return MCPAuthInfo{Status: MCPAuthNeedsAuth, Detail: status}
	case low == "failed" || low == "error":
		detail := errMsg
		if detail == "" {
			detail = status
		}
		return MCPAuthInfo{Status: MCPAuthFailed, Detail: detail}
	default:
		return MCPAuthInfo{Status: MCPAuthUnknown}
	}
}

func (m *Model) reloadMCPAuthStatus(providers ...agent.Provider) {
	m.seedMCPAuthFromSessions()
	loader := m.mcpMgr.authLoader
	if loader == nil {
		return
	}
	if len(providers) == 0 {
		providers = []agent.Provider{agent.Codex, agent.Claude}
	}
	if m.mcpMgr.loadingAuth == nil {
		m.mcpMgr.loadingAuth = map[agent.Provider]bool{}
	}
	for _, p := range providers {
		if m.mcpMgr.loadingAuth[p] {
			continue
		}
		provider := p
		m.mcpMgr.loadingAuth[provider] = true
		apply := func(res map[string]MCPAuthInfo, err error) {
			m.mcpMgr.loadingAuth[provider] = false
			if err != nil {
				slog.Debug("mcp auth status probe failed", "provider", provider, "error", err)
				return
			}
			if len(res) == 0 {
				return
			}
			if m.mcpMgr.authStatus == nil {
				m.mcpMgr.authStatus = map[agent.Provider]map[string]MCPAuthInfo{}
			}
			if m.mcpMgr.authStatus[provider] == nil {
				m.mcpMgr.authStatus[provider] = map[string]MCPAuthInfo{}
			}
			for k, v := range res {
				m.mcpMgr.authStatus[provider][strings.ToLower(k)] = v
			}
		}
		if m.post == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			res, err := loader(ctx, provider)
			cancel()
			apply(res, err)
			continue
		}
		post := m.post
		m.background(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			res, err := loader(ctx, provider)
			cancel()
			m.toMain(post, func() { apply(res, err) })
		})
	}
}

func (m *Model) mcpAuthFor(provider agent.Provider, serverName string) MCPAuthInfo {
	if pm := m.mcpMgr.authStatus[provider]; pm != nil {
		if info, ok := pm[strings.ToLower(strings.TrimSpace(serverName))]; ok {
			return info
		}
	}
	return MCPAuthInfo{Status: MCPAuthUnknown}
}

func (m *Model) mcpAuthProbing() bool {
	for _, loading := range m.mcpMgr.loadingAuth {
		if loading {
			return true
		}
	}
	return false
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
		m.toMain(post, func() { finish(list, err) })
	})
}

func (m *Model) mcpModal(c *ui.Context, tk *theme.Tokens) {
	if !m.mcpMgr.open {
		m.mcpMgr.adding = false
		m.mcpMgr.problem = ""
		if m.mcpMgr.oauthActive || m.mcpMgr.oauthCancel != nil {
			m.cancelMCPOAuth()
		}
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
						m.reloadMCPAuthStatus()
					}
					addLabel := locales.McpAddTitle()
					addVar := action.Primary
					if m.mcpMgr.adding {
						addLabel = locales.McpFormCollapse()
						addVar = 0
					}
					if action.Button(c, addLabel, action.ButtonProps{Size: theme.Small, Variant: addVar}).Shrink(0).Clicked() {
						if m.mcpMgr.adding {
							m.closeMCPForm()
						} else {
							m.mcpMgr.adding = true
							m.mcpMgr.editing = false
							m.mcpMgr.problem = ""
						}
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
							if m.mcpMgr.tab != tb.idx {
								m.mcpMgr.tab = tb.idx
								m.closeMCPForm()
							}
						}
					}
				})

				// Live OAuth progress / error banner.
				m.mcpOAuthBanner(c, tk)

				// Collapsible Add / Configure MCP server form (accessible from any tab).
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
	if !m.mcpMgr.open && (m.mcpMgr.oauthActive || m.mcpMgr.oauthCancel != nil) {
		m.cancelMCPOAuth()
	}
}

func (m *Model) mcpOAuthBanner(c *ui.Context, tk *theme.Tokens) {
	if m.mcpMgr.oauthActive {
		ui.Column(c).Padding(8, 12).Gap(6).Shrink(0).
			Radius(tk.BorderRadius).Border(1, tk.Primary).Background(tk.FillQuaternary).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, lucide.ExternalLink()).FontSize(13).TextColor(tk.Primary).Shrink(0)
				ui.Text(c, locales.ConnectorsOAuthPending(m.mcpMgr.oauthServer, providerName(m.mcpMgr.oauthProvider))).
					Grow(1).MinWidth(0).FontSize(12).TextColor(tk.Text)
				if m.mcpMgr.oauthURL != "" {
					if action.Button(c, locales.ConnectorsOAuthOpenBrowser(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Shrink(0).Clicked() {
						_ = mygo.Shell.OpenExternal(m.mcpMgr.oauthURL)
					}
					if action.Button(c, locales.ConnectorsOAuthCopyURL(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
						c.WriteClipboard(m.mcpMgr.oauthURL)
						m.toast(feedback.ToastProps{Title: locales.ConnectorsOAuthCopied(), Type: feedback.ToastInfo})
					}
				}
				if action.Button(c, locales.ConnectorsOAuthCancel(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
					m.cancelMCPOAuth()
				}
			})
			if m.mcpMgr.oauthURL != "" {
				ui.Text(c, m.mcpMgr.oauthURL).Font("monospace").FontSize(10.5).TextColor(tk.TextDescription).SingleLine().Selectable()
			}
		})
		return
	}
	if m.mcpMgr.oauthError != "" {
		ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Shrink(0).
			Radius(tk.BorderRadius).Border(1, tk.ErrorText).Background(tk.FillQuaternary).Children(func() {
			ui.Text(c, m.mcpMgr.oauthError).Grow(1).MinWidth(0).FontSize(12).TextColor(tk.ErrorText)
			if action.ActionIcon(c, lucide.X(), small(locales.ChangesClose())).Label(locales.ChangesClose()).Clicked() {
				m.mcpMgr.oauthError = ""
			}
		})
	}
}

type cloudListItemKind uint8

const (
	cloudItemCodexHeader cloudListItemKind = iota
	cloudItemCodexEmpty
	cloudItemCodexRow
	cloudItemClaudeHeader
	cloudItemClaudeEmpty
	cloudItemClaudeRow
)

type cloudListItem struct {
	kind     cloudListItemKind
	codexIdx int
	claude   agent.MCPStatus
}

func (it cloudListItem) key() mcpModalKey {
	switch it.kind {
	case cloudItemCodexHeader:
		return "cloud:codex-hdr"
	case cloudItemCodexEmpty:
		return "cloud:codex-empty"
	case cloudItemCodexRow:
		return mcpModalKey("cloud:codex:" + string(rune(it.codexIdx)))
	case cloudItemClaudeHeader:
		return "cloud:claude-hdr"
	case cloudItemClaudeEmpty:
		return "cloud:claude-empty"
	default:
		return mcpModalKey("cloud:claude:" + it.claude.Name)
	}
}

func (m *Model) connectorsCloudTab(c *ui.Context, tk *theme.Tokens) {
	claudeConns := m.claudeCloudConnectors()
	connectedCount := 0
	unconnectedCount := 0
	for _, conn := range m.mcpMgr.codexConnectors {
		if conn.Connected {
			connectedCount++
		} else {
			unconnectedCount++
		}
	}
	for _, srv := range claudeConns {
		if mcpHealthy(srv.Status) {
			connectedCount++
		} else {
			unconnectedCount++
		}
	}
	totalAll := len(m.mcpMgr.codexConnectors) + len(claudeConns)

	// Filter pills + search input keep hundreds of connectors fast and easy to browse.
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		filters := []struct {
			idx   int
			label string
		}{
			{cloudFilterConnected, locales.ConnectorsFilterConnected(strconv.Itoa(connectedCount))},
			{cloudFilterAll, locales.ConnectorsFilterAll(strconv.Itoa(totalAll))},
			{cloudFilterUnconnected, locales.ConnectorsFilterUnconnected(strconv.Itoa(unconnectedCount))},
		}
		for _, f := range filters {
			v := action.ButtonVariant(0)
			if m.mcpMgr.cloudFilter == f.idx {
				v = action.Primary
			}
			if action.Button(c.Key(mcpModalKey("cflt:"+f.label)), f.label, action.ButtonProps{Size: theme.Small, Variant: v}).Shrink(0).Clicked() {
				m.mcpMgr.cloudFilter = f.idx
			}
		}
		ui.Box(c).Grow(1).MinWidth(160).Children(func() {
			field.Input(c, &m.mcpMgr.cloudQuery, field.InputProps{
				Size:        theme.Small,
				Placeholder: locales.ConnectorsSearchPlaceholder(),
			}).Label(locales.ConnectorsSearchPlaceholder())
		})
	})

	query := strings.ToLower(strings.TrimSpace(m.mcpMgr.cloudQuery))
	// If the user hasn't connected any Codex app yet and hasn't typed a filter,
	// show all Codex apps on the default filter so the list isn't unexpectedly blank.
	effectiveFilter := m.mcpMgr.cloudFilter
	if effectiveFilter == cloudFilterConnected && connectedCount == 0 && totalAll > 0 && query == "" {
		effectiveFilter = cloudFilterAll
	}

	var codexMatches []int
	for i, conn := range m.mcpMgr.codexConnectors {
		switch effectiveFilter {
		case cloudFilterConnected:
			if !conn.Connected {
				continue
			}
		case cloudFilterUnconnected:
			if conn.Connected {
				continue
			}
		}
		if query != "" && !strings.Contains(strings.ToLower(conn.Name), query) &&
			!strings.Contains(strings.ToLower(conn.ID), query) &&
			!strings.Contains(strings.ToLower(conn.Description), query) {
			continue
		}
		codexMatches = append(codexMatches, i)
	}
	slices.SortStableFunc(codexMatches, func(a, b int) int {
		ca, cb := m.mcpMgr.codexConnectors[a], m.mcpMgr.codexConnectors[b]
		if ca.Connected != cb.Connected {
			if ca.Connected {
				return -1
			}
			return 1
		}
		if ca.Enabled != cb.Enabled {
			if ca.Enabled {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(ca.Name), strings.ToLower(cb.Name))
	})

	var claudeMatches []agent.MCPStatus
	for _, srv := range claudeConns {
		healthy := mcpHealthy(srv.Status)
		switch effectiveFilter {
		case cloudFilterConnected:
			if !healthy {
				continue
			}
		case cloudFilterUnconnected:
			if healthy {
				continue
			}
		}
		if query != "" && !strings.Contains(strings.ToLower(srv.Name), query) &&
			!strings.Contains(strings.ToLower(srv.Source), query) {
			continue
		}
		claudeMatches = append(claudeMatches, srv)
	}
	slices.SortStableFunc(claudeMatches, func(a, b agent.MCPStatus) int {
		ha, hb := mcpHealthy(a.Status), mcpHealthy(b.Status)
		if ha != hb {
			if ha {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	items := make([]cloudListItem, 0, len(codexMatches)+len(claudeMatches)+4)
	items = append(items, cloudListItem{kind: cloudItemCodexHeader})
	if !m.mcpMgr.loadingCodex && len(codexMatches) == 0 {
		items = append(items, cloudListItem{kind: cloudItemCodexEmpty})
	} else {
		for _, idx := range codexMatches {
			items = append(items, cloudListItem{kind: cloudItemCodexRow, codexIdx: idx})
		}
	}
	items = append(items, cloudListItem{kind: cloudItemClaudeHeader})
	if len(claudeMatches) == 0 {
		items = append(items, cloudListItem{kind: cloudItemClaudeEmpty})
	} else {
		for _, srv := range claudeMatches {
			items = append(items, cloudListItem{kind: cloudItemClaudeRow, claude: srv})
		}
	}

	// Virtualized ui.List only builds the ~10 visible rows per frame, keeping
	// scrolling smooth even when Codex returns hundreds of marketplace apps.
	m.mcpMgr.cloudList.Key = func(i int) any {
		it := items[i]
		if it.kind == cloudItemCodexRow {
			return mcpModalKey("cloud:codex:" + m.mcpMgr.codexConnectors[it.codexIdx].ID)
		}
		return it.key()
	}
	ui.List(c, &m.mcpMgr.cloudList, len(items), func(i int) {
		it := items[i]
		switch it.kind {
		case cloudItemCodexHeader:
			ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(2, 0).Children(func() {
				providerAvatar(c, tk, agent.Codex, agent.StatusIdle, 18)
				ui.Text(c, locales.ConnectorsCodexHeader()).FontSize(13).FontWeight(600).TextColor(tk.Text)
				if m.mcpMgr.loadingCodex {
					display.Tag(c, locales.ConnectorsLoading(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
				}
			})
		case cloudItemCodexEmpty:
			ui.Column(c).Padding(10, 12).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				ui.Text(c, locales.ConnectorsEmptyCodex()).FontSize(12).TextColor(tk.TextDescription)
			})
		case cloudItemCodexRow:
			m.codexConnectorRow(c, tk, it.codexIdx)
		case cloudItemClaudeHeader:
			ui.Column(c).Gap(8).Padding(6, 0, 2, 0).Children(func() {
				ui.Box(c).Height(1).Shrink(0).Background(tk.BorderSecondary)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					providerAvatar(c, tk, agent.Claude, agent.StatusIdle, 18)
					ui.Text(c, locales.ConnectorsClaudeHeader()).Grow(1).FontSize(13).FontWeight(600).TextColor(tk.Text)
					if m.mcpMgr.loadingAuth[agent.Claude] {
						display.Tag(c, locales.ConnectorsOAuthChecking(), display.TagProps{Size: theme.Small, Color: display.TagProcessing})
					}
					if action.Button(c, locales.ConnectorsManageClaude(), action.ButtonProps{Size: theme.Small}).Shrink(0).Clicked() {
						_ = mygo.Shell.OpenExternal(claudeConnectorsURL)
					}
				})
			})
		case cloudItemClaudeEmpty:
			ui.Column(c).Padding(10, 12).Radius(tk.BorderRadius).Border(1, tk.BorderSecondary).Background(tk.FillQuaternary).Children(func() {
				emptyMsg := locales.ConnectorsEmptyClaude()
				if m.mcpMgr.loadingAuth[agent.Claude] {
					emptyMsg = locales.ConnectorsOAuthChecking()
				}
				ui.Text(c, emptyMsg).FontSize(12).TextColor(tk.TextDescription)
			})
		case cloudItemClaudeRow:
			m.claudeConnectorRow(c, tk, it.claude)
		}
	}).Grow(1).Basis(0).MinHeight(0).Gap(6)
}

func (m *Model) codexConnectorRow(c *ui.Context, tk *theme.Tokens, idx int) {
	conn := &m.mcpMgr.codexConnectors[idx]
	ui.Row(c).Padding(8, 12).Gap(10).AlignItems(ui.Center).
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
				ui.Text(c, conn.Description).FontSize(11).TextColor(tk.TextDescription).SingleLine()
			}
		})
		if !conn.Connected && conn.InstallURL != "" {
			if action.Button(c, locales.ConnectorsConnect(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
				Label(locales.ConnectorsConnect() + " " + conn.ID).Shrink(0).Clicked() {
				_ = mygo.Shell.OpenExternal(conn.InstallURL)
			}
		}
		toggleLabel := locales.ConnectorsEnable()
		if conn.Enabled {
			toggleLabel = locales.ConnectorsDisable()
		}
		if action.Button(c, toggleLabel, action.ButtonProps{Size: theme.Small}).
			Label(toggleLabel + " " + conn.ID).Shrink(0).Clicked() {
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
		if !mcpHealthy(srv.Status) && m.mcpMgr.oauthRunner != nil {
			if action.Button(c, locales.ConnectorsOAuthLogin(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
				Label(locales.ConnectorsOAuthLogin() + " " + srv.Name).Shrink(0).Clicked() {
				m.startMCPOAuth(agent.Claude, srv.Name)
			}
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
			name := strings.TrimSpace(srv.Name)
			if name == "" {
				continue
			}
			key := strings.ToLower(name)
			if prev, ok := seen[key]; !ok || (!mcpHealthy(prev.Status) && mcpHealthy(srv.Status)) {
				seen[key] = srv
			}
		}
	}
	// Also populate claude.ai cloud connectors discovered via `claude mcp list`
	// so users see their connected Slack / Gmail / Atlassian cloud connectors
	// immediately on startup without having to run a Claude session first.
	if pm := m.mcpMgr.authStatus[agent.Claude]; pm != nil {
		for key, info := range pm {
			if !info.IsCloud {
				continue
			}
			name := strings.TrimSpace(info.DisplayName)
			if name == "" {
				name = key
			}
			status := ""
			switch info.Status {
			case MCPAuthConnected:
				status = "connected"
			case MCPAuthNeedsAuth:
				status = "needs-auth"
			case MCPAuthFailed:
				status = "failed"
			}
			cand := agent.MCPStatus{
				Name:   name,
				Status: status,
				Source: "claudeai",
			}
			if prev, ok := seen[key]; !ok || (!mcpHealthy(prev.Status) && mcpHealthy(cand.Status)) {
				seen[key] = cand
			}
		}
	}
	keys := slices.Sorted(maps.Keys(seen))
	out := make([]agent.MCPStatus, 0, len(keys))
	for _, k := range keys {
		out = append(out, seen[k])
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
						if tpl.AuthMode == config.ConnectorAuthOAuth {
							display.Tag(c, "OAuth", display.TagProps{Size: theme.Small, Color: display.TagProcessing}).Shrink(0)
						}
						if cnt > 0 {
							anyConnected := false
							anyNeedsAuth := false
							if tpl.AuthMode == config.ConnectorAuthOAuth {
								for _, p := range []agent.Provider{agent.Claude, agent.Codex} {
									switch m.mcpAuthFor(p, tpl.Entry.Name).Status {
									case MCPAuthConnected:
										anyConnected = true
									case MCPAuthNeedsAuth:
										anyNeedsAuth = true
									}
								}
							}
							switch {
							case anyConnected:
								display.Tag(c, locales.ConnectorsOAuthConnected(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
							case anyNeedsAuth:
								display.Tag(c, locales.ConnectorsOAuthNeedsAuth(), display.TagProps{Size: theme.Small, Color: display.TagWarning}).Shrink(0)
							default:
								display.Tag(c, locales.ConnectorsInstalled(), display.TagProps{Size: theme.Small, Color: display.TagSuccess}).Shrink(0)
							}
						}
					})
					ui.Text(c, tpl.Description).FontSize(12).TextColor(tk.TextDescription)
					endpoint := tpl.Entry.URL
					if tpl.Entry.Command != "" {
						endpoint = tpl.Entry.Command + " " + strings.Join(tpl.Entry.Args, " ")
					}
					ui.Text(c, endpoint).Font("monospace").FontSize(11).TextColor(tk.TextQuaternary).SingleLine()
				})
				if action.ActionIcon(c, lucide.SlidersHorizontal(), small(locales.ConnectorsCustomize())).
					Label(locales.ConnectorsCustomize() + " " + tpl.ID).Clicked() {
					m.prefillMCPTemplate(tpl)
				}
				switch tpl.AuthMode {
				case config.ConnectorAuthOAuth:
					btnLabel := locales.ConnectorsConnectOAuth()
					if cnt > 0 {
						btnLabel = locales.ConnectorsOAuthLogin()
					}
					if action.Button(c, btnLabel, action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Label(btnLabel + " " + tpl.ID).Shrink(0).Clicked() {
						m.installAndAuthTemplate(tpl)
					}
				case config.ConnectorAuthNone:
					if action.Button(c, locales.ConnectorsQuickInstall(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Label(locales.ConnectorsQuickInstall() + " " + tpl.ID).Shrink(0).Clicked() {
						m.syncMCPServer(tpl.Entry, []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity})
					}
				default:
					if action.Button(c, locales.ConnectorsInstall(), action.ButtonProps{
						Size:    theme.Small,
						Variant: action.Primary,
					}).Label(locales.ConnectorsInstall() + " " + tpl.ID).Shrink(0).Clicked() {
						m.prefillMCPTemplate(tpl)
					}
				}
			})
		}
	})
}

func (m *Model) prefillMCPTemplate(tpl config.ConnectorTemplate) {
	m.mcpMgr.adding = true
	m.mcpMgr.editing = false
	m.mcpMgr.problem = ""
	m.mcpMgr.name = tpl.Entry.Name
	m.mcpMgr.command = tpl.Entry.Command
	m.mcpMgr.editOrigin = nil
	m.mcpMgr.argsText = formatMCPArgs(tpl.Entry.Args)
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
		ui.Spacer(c)
		if m.mcpAuthProbing() {
			ui.Text(c, locales.ConnectorsOAuthChecking()).FontSize(11).TextColor(tk.TextDescription).SingleLine().Shrink(0)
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
				entry, ok := r.present[p]
				col := display.TagColor("")
				label := providerName(p) + " ✗"
				if ok {
					col = display.TagSuccess
					label = providerName(p) + " ✓"
					if entry.URL != "" {
						switch m.mcpAuthFor(p, entry.Name).Status {
						case MCPAuthConnected:
							col = display.TagSuccess
							label = providerName(p) + " · " + locales.ConnectorsOAuthConnected()
						case MCPAuthNeedsAuth:
							col = display.TagWarning
							label = providerName(p) + " · " + locales.ConnectorsOAuthNeedsAuth()
						case MCPAuthFailed:
							col = display.TagError
							label = providerName(p) + " · " + locales.ConnectorsOAuthStatusFailed()
						}
					}
				}
				display.Tag(c, label, display.TagProps{Size: theme.Small, Color: col}).Shrink(0)
			}
			ui.Spacer(c)
			if len(missing) > 0 {
				if action.Button(c, locales.McpSyncAll(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
					Label(locales.McpSyncAll() + " " + r.name).Shrink(0).Clicked() {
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
			if r.canonical.URL != "" && m.mcpMgr.oauthRunner != nil {
				for _, p := range []agent.Provider{agent.Claude, agent.Codex} {
					entry, ok := r.present[p]
					if !ok {
						continue
					}
					auth := m.mcpAuthFor(p, entry.Name)
					btnText := locales.ConnectorsOAuthFor(providerName(p))
					btnVar := action.Primary
					if auth.Status == MCPAuthConnected {
						btnText = locales.ConnectorsOAuthReauthFor(providerName(p))
						btnVar = 0
					}
					if action.Button(c.Key(mcpModalKey("oauth:"+r.name+":"+string(p))), btnText, action.ButtonProps{Size: theme.Small, Variant: btnVar}).
						Label("oauth " + r.name + " " + string(p)).Shrink(0).Clicked() {
						m.startMCPOAuth(p, entry.Name)
					}
				}
			}
			for _, p := range missing {
				if action.Button(c.Key(mcpModalKey("sync:"+r.name+":"+string(p))), locales.McpSyncTo(providerName(p)), action.ButtonProps{Size: theme.Small}).
					Label(locales.McpSyncTo(providerName(p)) + " " + r.name).Shrink(0).Clicked() {
					m.syncMCPServer(r.canonical, []agent.Provider{p})
				}
			}
			ui.Spacer(c)
			if action.ActionIcon(c, lucide.Pencil(), small(locales.ConnectorsCustomize())).
				Label("edit " + r.name).Clicked() {
				m.prefillMCPEntry(r.canonical, r.present)
			}
			for _, p := range allProviders {
				if _, ok := r.present[p]; !ok {
					continue
				}
				if action.Button(c.Key(mcpModalKey("rm:"+r.name+":"+string(p))), "× "+providerName(p), action.ButtonProps{Size: theme.Small}).
					Label("remove " + r.name + " " + string(p)).Shrink(0).Clicked() {
					m.deleteMCPServer(p, r.name)
				}
			}
		})
	})
}

func (m *Model) prefillMCPEntry(entry config.MCPServerEntry, present map[agent.Provider]config.MCPServerEntry) {
	m.mcpMgr.adding = true
	m.mcpMgr.editing = true
	m.mcpMgr.problem = ""
	m.mcpMgr.name = entry.Name
	m.mcpMgr.command = entry.Command
	m.mcpMgr.argsText = formatMCPArgs(entry.Args)
	m.mcpMgr.url = entry.URL
	m.mcpMgr.envText = formatMCPEnv(entry.Env)
	m.mcpMgr.editOrigin = maps.Clone(present)
	// The form shows one engine's server. Tick only the engines whose server
	// is that same one: another engine may hold a different server under
	// this name (a remote URL with its auth), which saving must not replace.
	m.mcpMgr.targets = map[agent.Provider]bool{}
	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		e, ok := present[p]
		m.mcpMgr.targets[p] = len(present) == 0 || (ok && sameMCPEntry(e, entry))
	}
}

// sameMCPEntry reports whether a and b are the same server as the form
// shows it: name, command, args, url and env.
func sameMCPEntry(a, b config.MCPServerEntry) bool {
	return a.Name == b.Name && a.Command == b.Command && a.URL == b.URL &&
		slices.Equal(a.Args, b.Args) && maps.Equal(a.Env, b.Env)
}

func (m *Model) mcpAddForm(c *ui.Context, tk *theme.Tokens) {
	ui.Column(c).Padding(10, 12).Gap(8).Shrink(0).Radius(tk.BorderRadius).Border(1, tk.Primary).Background(tk.BgElevated).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, lucide.Plug()).FontSize(13).TextColor(tk.Primary).Shrink(0)
			ui.Text(c, locales.McpAddTitle()).FontSize(12).FontWeight(600).TextColor(tk.Text)
			ui.Spacer(c)
			if action.ActionIcon(c, lucide.X(), small(locales.ChangesClose())).Label(locales.McpFormCollapse()).Clicked() {
				m.closeMCPForm()
			}
		})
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
				// One arg per line, so an arg with spaces stays whole.
				field.TextArea(c, &m.mcpMgr.argsText, field.TextAreaProps{Placeholder: "-y\n@upstash/context7-mcp", MinRows: 2, MaxRows: 5}).Label(locales.McpArgsLabel())
			})
		})
		ui.Row(c).Gap(8).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.McpURLLabel())
				field.Input(c, &m.mcpMgr.url, field.InputProps{Size: theme.Small, Placeholder: "https://mcp.example.com/mcp"}).Label(locales.McpURLLabel())
			})
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				formLabel(c, tk, locales.McpEnvLabel())
				// One KEY=VALUE per line; a multi-line value is shown quoted ("a\nb").
				field.TextArea(c, &m.mcpMgr.envText, field.TextAreaProps{Placeholder: "API_KEY=xxx", MinRows: 2, MaxRows: 5}).Label(locales.McpEnvLabel())
			})
		})
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
				v := m.mcpMgr.targets[p]
				choice.Checkbox(c.Key(mcpModalKey("tgt:"+string(p))), &v, providerName(p), choice.CheckboxProps{})
				m.mcpMgr.targets[p] = v
			}
			ui.Spacer(c)
			if action.Button(c, locales.ConfirmCancel(), action.ButtonProps{Size: theme.Small}).Clicked() {
				m.closeMCPForm()
			}
			if action.Button(c, locales.McpAddButton(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
				m.saveNewMCPServer()
			}
		})
		if m.mcpMgr.problem != "" {
			ui.Text(c, m.mcpMgr.problem).FontSize(12).TextColor(tk.ErrorText)
		}
	})
}

func (m *Model) toolsInUse() config.Tools {
	if m.settings.hooks != nil {
		return m.settings.hooks.InUse
	}
	return config.Tools{}
}

func (m *Model) preferredOAuthProvider() agent.Provider {
	inUse := m.toolsInUse()
	if s, ok := m.Selected(); ok {
		if s.Provider == agent.Codex && (inUse.Codex != "" || inUse.Claude == "") {
			return agent.Codex
		}
		if s.Provider == agent.Claude && (inUse.Claude != "" || inUse.Codex == "") {
			return agent.Claude
		}
	}
	if inUse.Claude != "" {
		return agent.Claude
	}
	if inUse.Codex != "" {
		return agent.Codex
	}
	return agent.Claude
}

func (m *Model) installAndAuthTemplate(tpl config.ConnectorTemplate) {
	installed := m.installedMCPEntries(tpl.Entry.Name)
	if len(installed) == 0 {
		// Not set up yet: write the remote MCP endpoint into all 3 engines.
		// A connector already set up keeps its own URL (a proxy, say) and
		// auth: signing in never rewrites it.
		m.syncMCPServer(tpl.Entry, []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity})
		if m.mcpMgr.problem != "" {
			return
		}
	}
	// If the user has a Codex session active and Codex already exposes a cloud
	// connector with an OAuth install URL for this service, open it directly;
	// otherwise invoke native CLI OAuth (`claude mcp login` / `codex mcp login`).
	provider := m.preferredOAuthProvider()
	if provider == agent.Codex && strings.EqualFold(tpl.ID, "github") {
		for _, conn := range m.mcpMgr.codexConnectors {
			if (strings.EqualFold(conn.ID, tpl.ID) || strings.EqualFold(conn.Name, tpl.Name)) && conn.InstallURL != "" {
				_ = mygo.Shell.OpenExternal(conn.InstallURL)
				return
			}
		}
		// GitHub's remote Copilot MCP uses standard OAuth via Claude CLI when available.
		if m.toolsInUse().Claude != "" {
			provider = agent.Claude
		}
	}
	name := tpl.Entry.Name
	if len(installed) > 0 {
		var ok bool
		if provider, name, ok = m.oauthTargetForInstalled(installed, provider); !ok {
			return
		}
	}
	m.startMCPOAuth(provider, name)
}

// installedMCPEntries returns, per engine, the configured server whose
// name matches name, ignoring case.
func (m *Model) installedMCPEntries(name string) map[agent.Provider]config.MCPServerEntry {
	out := map[agent.Provider]config.MCPServerEntry{}
	for p, list := range m.mcpMgr.byEngine {
		for _, e := range list {
			if strings.EqualFold(e.Name, name) {
				out[p] = e
				break
			}
		}
	}
	return out
}

// oauthTargetForInstalled picks the engine to sign in on for a connector
// already set up: preferred if it has the server, else the other CLI that
// has it. If neither CLI has it, the server as configured (not the catalog
// template) is copied to preferred, which had none.
func (m *Model) oauthTargetForInstalled(installed map[agent.Provider]config.MCPServerEntry, preferred agent.Provider) (agent.Provider, string, bool) {
	for _, p := range []agent.Provider{preferred, agent.Claude, agent.Codex} {
		if e, ok := installed[p]; ok {
			return p, e.Name, true
		}
	}
	for _, p := range []agent.Provider{agent.Claude, agent.Codex, agent.Antigravity} {
		if e, ok := installed[p]; ok {
			m.syncMCPServer(e, []agent.Provider{preferred})
			return preferred, e.Name, m.mcpMgr.problem == ""
		}
	}
	return preferred, "", false
}

func (m *Model) startMCPOAuth(provider agent.Provider, serverName string) {
	runner := m.mcpMgr.oauthRunner
	if runner == nil {
		return
	}
	if m.mcpMgr.oauthCancel != nil {
		m.mcpMgr.oauthCancel()
		m.mcpMgr.oauthCancel = nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), mcpOAuthTimeout)
	m.mcpMgr.oauthActive = true
	m.mcpMgr.oauthServer = serverName
	m.mcpMgr.oauthProvider = provider
	m.mcpMgr.oauthURL = ""
	m.mcpMgr.oauthCancel = cancel
	m.mcpMgr.oauthError = ""

	post := m.post
	onAuthURL := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" {
			return
		}
		setURL := func() {
			if m.mcpMgr.oauthActive && m.mcpMgr.oauthServer == serverName && m.mcpMgr.oauthProvider == provider {
				m.mcpMgr.oauthURL = u
			}
		}
		m.toMain(post, setURL)
	}
	runCtx := WithMCPOAuthURLCallback(ctx, onAuthURL)

	finish := func(err error) {
		// Ignore stale completions if another OAuth flow superseded this one.
		if m.mcpMgr.oauthServer == serverName && m.mcpMgr.oauthProvider == provider {
			m.mcpMgr.oauthActive = false
			m.mcpMgr.oauthURL = ""
			m.mcpMgr.oauthCancel = nil
		}
		if err != nil {
			if ctx.Err() == context.Canceled {
				return
			}
			slog.Warn("mcp oauth login failed", "provider", provider, "server", serverName, "error", err)
			m.mcpMgr.oauthError = locales.ConnectorsOAuthFailed(serverName, providerName(provider), err.Error())
			m.toast(feedback.ToastProps{Title: m.mcpMgr.oauthError, Type: feedback.ToastError})
			return
		}
		m.mcpMgr.oauthError = ""
		if m.mcpMgr.authStatus == nil {
			m.mcpMgr.authStatus = map[agent.Provider]map[string]MCPAuthInfo{}
		}
		if m.mcpMgr.authStatus[provider] == nil {
			m.mcpMgr.authStatus[provider] = map[string]MCPAuthInfo{}
		}
		m.mcpMgr.authStatus[provider][strings.ToLower(strings.TrimSpace(serverName))] = MCPAuthInfo{Status: MCPAuthConnected}
		m.reloadMCPConfigs()
		m.reloadCodexConnectors()
		m.reloadMCPAuthStatus(provider)
		m.toast(feedback.ToastProps{
			Title: locales.ConnectorsOAuthDone(serverName, providerName(provider)),
			Type:  feedback.ToastSuccess,
		})
	}

	if post == nil {
		defer cancel()
		finish(runner(runCtx, provider, serverName))
		return
	}
	m.background(func() {
		defer cancel()
		err := runner(runCtx, provider, serverName)
		m.toMain(post, func() { finish(err) })
	})
}

func (m *Model) cancelMCPOAuth() {
	if m.mcpMgr.oauthCancel != nil {
		m.mcpMgr.oauthCancel()
		m.mcpMgr.oauthCancel = nil
	}
	m.mcpMgr.oauthActive = false
	m.mcpMgr.oauthURL = ""
}

func (m *Model) saveNewMCPServer() {
	entry := config.MCPServerEntry{
		Name:    strings.TrimSpace(m.mcpMgr.name),
		Command: strings.TrimSpace(m.mcpMgr.command),
		Args:    parseMCPArgs(m.mcpMgr.argsText),
		URL:     strings.TrimSpace(m.mcpMgr.url),
	}
	if env := parseMCPEnv(m.mcpMgr.envText); len(env) > 0 {
		entry.Env = env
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
	if m.mcpMgr.editing {
		// An engine whose server already is what the form saves is left
		// alone, so saving an edit without a change writes nothing.
		targets = slices.DeleteFunc(targets, func(p agent.Provider) bool {
			orig, ok := m.mcpMgr.editOrigin[p]
			return ok && sameMCPEntry(orig, entry)
		})
	}
	if len(targets) > 0 {
		m.writeMCPServer(entry, targets, m.mcpMgr.editing)
	}
	if m.mcpMgr.problem == "" {
		m.mcpMgr.name = ""
		m.mcpMgr.command = ""
		m.mcpMgr.argsText = ""
		m.mcpMgr.url = ""
		m.mcpMgr.envText = ""
		m.mcpMgr.adding = false
		m.mcpMgr.editing = false
		m.mcpMgr.editOrigin = nil
	}
}

func (m *Model) syncMCPServer(entry config.MCPServerEntry, targets []agent.Provider) {
	m.writeMCPServer(entry, targets, false)
}

// writeMCPServer adds entry to each target engine, merging into a server of
// that name. An edit instead writes the args and env the form showed as
// they are now, so what the user removed there goes.
func (m *Model) writeMCPServer(entry config.MCPServerEntry, targets []agent.Provider, edit bool) {
	st := m.mcpStore()
	write := st.Upsert
	if edit {
		write = st.Edit
	}
	var syncedNames []string
	for _, p := range targets {
		if err := write(p, entry); err != nil {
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
