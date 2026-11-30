package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

var (
	_ agent.SessionLister        = (*Driver)(nil)
	_ agent.SessionHistoryLoader = (*Driver)(nil)
)

// ListExternal lists recent non-archived Codex threads from the running app
// server so the user can import and resume terminal sessions in agent-desk.
func (d *Driver) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	c, err := d.client(ctx)
	if err != nil || c == nil {
		return nil, err
	}
	var res struct {
		Data []struct {
			ID        string  `json:"id"`
			Name      *string `json:"name"`
			Preview   string  `json:"preview"`
			Cwd       string  `json:"cwd"`
			UpdatedAt int64   `json:"updatedAt"`
		} `json:"data"`
	}
	params := map[string]any{
		"limit":         30,
		"archived":      false,
		"sortKey":       "updated_at",
		"sortDirection": "desc",
	}
	if err := c.call(ctx, "thread/list", params, &res); err != nil {
		return nil, err
	}
	out := make([]agent.ExternalSession, 0, len(res.Data))
	for _, th := range res.Data {
		if th.ID == "" || !filepath.IsAbs(th.Cwd) {
			continue
		}
		title := ""
		if th.Name != nil {
			title = strings.TrimSpace(*th.Name)
		}
		if title == "" {
			title = firstNonEmptyLine(th.Preview)
		}
		out = append(out, agent.ExternalSession{
			Provider:   agent.Codex,
			ProviderID: th.ID,
			Title:      title,
			Cwd:        filepath.Clean(th.Cwd),
			UpdatedAt:  time.Unix(th.UpdatedAt, 0),
		})
	}
	return out, nil
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			if r := []rune(t); len(r) > 60 {
				return string(r[:60]) + "…"
			}
			return t
		}
	}
	return ""
}

// LoadExternalHistory reads historical turns from the Codex app server via
// thread/read (includeTurns: true) so imported sessions display their context.
func (d *Driver) LoadExternalHistory(ctx context.Context, ext agent.ExternalSession) (agent.SessionHistory, error) {
	if ext.ProviderID == "" {
		return agent.SessionHistory{}, nil
	}
	c, err := d.client(ctx)
	if err != nil || c == nil {
		return agent.SessionHistory{}, err
	}
	var res struct {
		Thread struct {
			Turns []struct {
				Items []json.RawMessage `json:"items"`
			} `json:"turns"`
		} `json:"thread"`
	}
	if err := c.call(ctx, "thread/read", map[string]any{
		"threadId":     ext.ProviderID,
		"includeTurns": true,
	}, &res); err != nil {
		return agent.SessionHistory{}, err
	}
	var (
		items []agent.Item
		seq   int
	)
	for _, turn := range res.Thread.Turns {
		for _, raw := range turn.Items {
			var it struct {
				Type             string   `json:"type"`
				Text             string   `json:"text"`
				Summary          []string `json:"summary"`
				Content          []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				Command          string `json:"command"`
				AggregatedOutput string `json:"aggregatedOutput"`
				ExitCode         *int   `json:"exitCode"`
				Tool             string `json:"tool"`
				Server           string `json:"server"`
			}
			if json.Unmarshal(raw, &it) != nil {
				continue
			}
			switch it.Type {
			case "userMessage":
				var parts []string
				for _, p := range it.Content {
					if t := strings.TrimSpace(p.Text); t != "" {
						parts = append(parts, t)
					}
				}
				if len(parts) > 0 {
					seq++
					items = append(items, agent.Item{ID: fmt.Sprintf("cx-u-%d", seq), Kind: agent.ItemUser, Text: strings.Join(parts, "\n")})
				}
			case "reasoning":
				text := strings.TrimSpace(strings.Join(it.Summary, "\n"))
				if text != "" {
					seq++
					items = append(items, agent.Item{ID: fmt.Sprintf("cx-t-%d", seq), Kind: agent.ItemThinking, Text: text})
				}
			case "commandExecution":
				seq++
				failed := it.ExitCode != nil && *it.ExitCode != 0
				items = append(items, agent.Item{
					ID: fmt.Sprintf("cx-cmd-%d", seq), Kind: agent.ItemTool,
					Title: strings.TrimSpace(it.Command), Text: strings.TrimSpace(it.AggregatedOutput), Failed: failed,
				})
			case "mcpToolCall":
				seq++
				title := strings.TrimSpace(it.Tool)
				if it.Server != "" {
					title = it.Server + "." + title
				}
				items = append(items, agent.Item{ID: fmt.Sprintf("cx-mcp-%d", seq), Kind: agent.ItemTool, Title: title})
			case "agentMessage":
				if t := strings.TrimSpace(it.Text); t != "" {
					seq++
					items = append(items, agent.Item{ID: fmt.Sprintf("cx-a-%d", seq), Kind: agent.ItemAgent, Text: t})
				}
			}
		}
	}
	return agent.SessionHistory{Items: items}, nil
}
