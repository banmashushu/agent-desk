package codex

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

var _ agent.SessionLister = (*Driver)(nil)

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
