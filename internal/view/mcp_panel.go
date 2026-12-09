package view

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"

	"agent-desk/internal/agent"
	"agent-desk/locales"
)

type mcpKey string

// mcpSection lists the selected session's MCP servers and their live status.
func (m *Model) mcpSection(c *ui.Context, tk *theme.Tokens) {
	s, ok := m.Selected()
	if !ok || len(s.MCPServers) == 0 {
		return
	}
	connected := 0
	for _, srv := range s.MCPServers {
		if mcpHealthy(srv.Status) {
			connected++
		}
	}
	ui.Box(c).Height(1).Background(tk.BorderSecondary)
	ui.Column(c).Padding(12).Gap(6).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, locales.PanelMCP()).Grow(1).FontWeight(600).TextColor(tk.Text)
			display.Tag(c, fmt.Sprintf("%d/%d", connected, len(s.MCPServers)), display.TagProps{Size: theme.Small})
			if action.ActionIcon(c, lucide.SlidersHorizontal(), small(locales.McpManagerOpen())).Label(locales.McpManagerOpen()).Clicked() {
				m.OpenMCPManager()
			}
		})
		for _, srv := range s.MCPServers {
			m.mcpRow(c.Key(mcpKey(srv.Name)), tk, s.Provider, srv)
		}
	})
}

func (m *Model) mcpRow(c *ui.Context, tk *theme.Tokens, provider agent.Provider, srv agent.MCPStatus) {
	info := mcpAuthInfoFromSessionStatus(srv.Status, srv.Error)
	dotColor := tk.TextDescription
	switch {
	case mcpHealthy(srv.Status):
		dotColor = tk.SuccessText
	case info.Status == MCPAuthNeedsAuth || srv.Status == "starting":
		dotColor = tk.WarningText
	case srv.Status == "failed" || srv.Status == "error":
		dotColor = tk.ErrorText
	}
	ui.Column(c).Gap(2).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(7, 7).Radius(4).Background(dotColor).Shrink(0)
			ui.Text(c, srv.Name).Grow(1).MinWidth(0).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine()
			if info.Status == MCPAuthNeedsAuth && m.mcpMgr.oauthRunner != nil && (provider == agent.Claude || provider == agent.Codex) {
				if action.Button(c, locales.ConnectorsOAuthLogin(), action.ButtonProps{Size: theme.Small, Variant: action.Primary}).
					Label("panel-oauth " + srv.Name).Shrink(0).Clicked() {
					m.OpenMCPManager()
					m.startMCPOAuth(provider, srv.Name)
				}
			} else if srv.Status != "" {
				ui.Text(c, srv.Status).FontSize(11).TextColor(dotColor).Shrink(0)
			}
		})
		if srv.Error != "" {
			ui.Text(c, firstLine(srv.Error)).FontSize(11).TextColor(tk.ErrorText).SingleLine()
		}
	})
}

func mcpHealthy(status string) bool {
	s := strings.ToLower(status)
	return s == "connected" || s == "ready"
}
