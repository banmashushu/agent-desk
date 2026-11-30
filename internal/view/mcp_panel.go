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
	ui.Column(c).Padding(12).Gap(6).Radius(tk.BorderRadiusLG).Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, locales.PanelMCP()).Grow(1).FontWeight(600).TextColor(tk.Text)
			display.Tag(c, fmt.Sprintf("%d/%d", connected, len(s.MCPServers)), display.TagProps{Size: theme.Small})
			if action.ActionIcon(c, lucide.SlidersHorizontal(), small(locales.McpManagerOpen())).Label(locales.McpManagerOpen()).Clicked() {
				m.OpenMCPManager()
			}
		})
		for _, srv := range s.MCPServers {
			m.mcpRow(c.Key(mcpKey(srv.Name)), tk, srv)
		}
	})
}

func (m *Model) mcpRow(c *ui.Context, tk *theme.Tokens, srv agent.MCPStatus) {
	dotColor := tk.TextDescription
	switch {
	case mcpHealthy(srv.Status):
		dotColor = tk.SuccessText
	case srv.Status == "starting":
		dotColor = tk.WarningText
	case srv.Status == "failed" || srv.Status == "error":
		dotColor = tk.ErrorText
	}
	ui.Column(c).Gap(2).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(7, 7).Radius(4).Background(dotColor).Shrink(0)
			ui.Text(c, srv.Name).Grow(1).MinWidth(0).Font("monospace").FontSize(tk.FontSizeSM).TextColor(tk.Text).SingleLine()
			if srv.Status != "" {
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
