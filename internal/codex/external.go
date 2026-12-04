package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

var (
	_ agent.SessionLister        = (*Driver)(nil)
	_ agent.SessionHistoryLoader = (*Driver)(nil)
)

const (
	codexExternalPageSize = 100
	codexExternalMaxPages = 50
)

// ListExternal lists non-archived Codex threads from the running app server,
// paging through nextCursor so older unimported sessions are not hidden behind
// threads already present in agent-desk.
func (d *Driver) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	c, err := d.client(ctx)
	if err != nil || c == nil {
		return nil, err
	}
	var (
		out         []agent.ExternalSession
		seenIDs     = map[string]bool{}
		seenCursors = map[string]bool{}
		cursor      string
	)
	for page := 0; page < codexExternalMaxPages; page++ {
		if ctx.Err() != nil {
			if len(out) > 0 {
				return out, nil
			}
			return nil, ctx.Err()
		}
		var res struct {
			Data []struct {
				ID        string  `json:"id"`
				Name      *string `json:"name"`
				Preview   string  `json:"preview"`
				Cwd       string  `json:"cwd"`
				UpdatedAt int64   `json:"updatedAt"`
			} `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		params := map[string]any{
			"limit":         codexExternalPageSize,
			"archived":      false,
			"sortKey":       "updated_at",
			"sortDirection": "desc",
		}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := c.call(ctx, "thread/list", params, &res); err != nil {
			if len(out) > 0 {
				return out, nil
			}
			return nil, err
		}
		for _, th := range res.Data {
			if th.ID == "" || seenIDs[th.ID] || !filepath.IsAbs(th.Cwd) {
				continue
			}
			seenIDs[th.ID] = true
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
		if res.NextCursor == nil {
			break
		}
		next := strings.TrimSpace(*res.NextCursor)
		if next == "" || seenCursors[next] || len(res.Data) == 0 {
			break
		}
		seenCursors[next] = true
		cursor = next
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
			Path  *string `json:"path"`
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
		steps []agent.Step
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
			case "plan":
				if t := strings.TrimSpace(it.Text); t != "" {
					seq++
					items = append(items, agent.Item{ID: fmt.Sprintf("cx-a-%d", seq), Kind: agent.ItemAgent, Text: t})
					if parsed := parseChecklistSteps(t); len(parsed) > 0 {
						steps = parsed
					}
				}
			}
		}
	}
	if res.Thread.Path != nil && strings.TrimSpace(*res.Thread.Path) != "" {
		if rolloutSteps := readCodexRolloutSteps(strings.TrimSpace(*res.Thread.Path)); len(rolloutSteps) > 0 {
			steps = rolloutSteps
		}
	}
	return agent.SessionHistory{Items: items, Steps: steps}, nil
}

// readCodexRolloutSteps scans a Codex rollout JSONL file for the latest
// update_plan tool call or plan_update event so imported/synced Codex sessions
// preserve their live task checklist card.
func readCodexRolloutSteps(path string) []agent.Step {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	var latest []agent.Step
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || (!strings.Contains(line, "update_plan") && !strings.Contains(line, "plan_update")) {
			continue
		}
		var rec struct {
			Type    string `json:"type"`
			Payload struct {
				Type      string          `json:"type"`
				Name      string          `json:"name"`
				Arguments string          `json:"arguments"`
				Plan      json.RawMessage `json:"plan"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if rec.Payload.Name == "update_plan" && rec.Payload.Arguments != "" {
			var args struct {
				Plan []struct {
					Step   string `json:"step"`
					Status string `json:"status"`
				} `json:"plan"`
			}
			if json.Unmarshal([]byte(rec.Payload.Arguments), &args) == nil && len(args.Plan) > 0 {
				var out []agent.Step
				for _, entry := range args.Plan {
					if s := strings.TrimSpace(entry.Step); s != "" {
						out = append(out, agent.Step{Title: s, Status: agent.NormalizeStepStatus(entry.Status)})
					}
				}
				if len(out) > 0 {
					latest = out
				}
			}
		} else if rec.Payload.Type == "plan_update" && len(rec.Payload.Plan) > 0 {
			var plan []struct {
				Step   string `json:"step"`
				Status string `json:"status"`
			}
			if json.Unmarshal(rec.Payload.Plan, &plan) == nil && len(plan) > 0 {
				var out []agent.Step
				for _, entry := range plan {
					if s := strings.TrimSpace(entry.Step); s != "" {
						out = append(out, agent.Step{Title: s, Status: agent.NormalizeStepStatus(entry.Status)})
					}
				}
				if len(out) > 0 {
					latest = out
				}
			}
		}
	}
	return latest
}

func parseChecklistSteps(md string) []agent.Step {
	var out []agent.Step
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimSpace(raw)
		for _, pfx := range []string{"- ", "* "} {
			if strings.HasPrefix(line, pfx) {
				rest := strings.TrimSpace(strings.TrimPrefix(line, pfx))
				switch {
				case strings.HasPrefix(rest, "[x] ") || strings.HasPrefix(rest, "[X] "):
					if t := strings.TrimSpace(rest[4:]); t != "" {
						out = append(out, agent.Step{Title: t, Status: agent.StepDone})
					}
				case strings.HasPrefix(rest, "[ ] "):
					if t := strings.TrimSpace(rest[4:]); t != "" {
						out = append(out, agent.Step{Title: t, Status: agent.StepPending})
					}
				case strings.HasPrefix(rest, "[-] ") || strings.HasPrefix(rest, "[~] "):
					if t := strings.TrimSpace(rest[4:]); t != "" {
						out = append(out, agent.Step{Title: t, Status: agent.StepInProgress})
					}
				}
			}
		}
	}
	return out
}
