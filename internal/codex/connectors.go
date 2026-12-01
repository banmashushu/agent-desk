package codex

import (
	"context"
	"fmt"

	"agent-desk/internal/agent"
)

const maxConnectorPages = 10

type wireAppInfo struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Description  *string `json:"description"`
	InstallURL   *string `json:"installUrl"`
	IsAccessible bool    `json:"isAccessible"`
	IsEnabled    bool    `json:"isEnabled"`
}

// Connectors queries the running Codex app-server via app/list and returns all
// available Codex apps/connectors along with their connection and config state.
func (c *Client) Connectors(ctx context.Context) ([]agent.Connector, error) {
	var out []agent.Connector
	seen := map[string]bool{}
	cursor := ""
	for range maxConnectorPages {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res struct {
			Data       []wireAppInfo `json:"data"`
			NextCursor *string       `json:"nextCursor"`
		}
		if err := c.call(ctx, "app/list", params, &res); err != nil {
			return out, fmt.Errorf("codex: app/list: %w", err)
		}
		for _, a := range res.Data {
			if a.ID == "" || seen[a.ID] {
				continue
			}
			seen[a.ID] = true
			desc := ""
			if a.Description != nil {
				desc = *a.Description
			}
			installURL := ""
			if a.InstallURL != nil {
				installURL = *a.InstallURL
			}
			name := a.Name
			if name == "" {
				name = a.ID
			}
			out = append(out, agent.Connector{
				ID:          a.ID,
				Name:        name,
				Description: desc,
				Provider:    agent.Codex,
				Connected:   a.IsAccessible,
				Enabled:     a.IsEnabled,
				InstallURL:  installURL,
				Source:      "codex-app",
			})
		}
		if res.NextCursor == nil || *res.NextCursor == "" {
			break
		}
		cursor = *res.NextCursor
	}
	return out, nil
}

// Connectors queries Codex's available connectors through its active client.
func (d *Driver) Connectors(ctx context.Context) ([]agent.Connector, error) {
	c, err := d.client(ctx)
	if err != nil {
		return nil, err
	}
	return c.Connectors(ctx)
}
