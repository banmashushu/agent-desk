package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

var (
	_ agent.SessionLister        = (*Driver)(nil)
	_ agent.SessionHistoryLoader = (*Driver)(nil)
)

const (
	maxExternalClaude      = 30
	maxClaudeHeaderScanLen = 128 << 10
	maxClaudeLineLen       = 4 << 20
	maxClaudeImportedItems = 400
)

// ListExternal scans ~/.claude/projects/*/*.jsonl for recent Claude Code
// sessions so the user can import and resume them in agent-desk.
func (d *Driver) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, nil
	}
	return scanClaudeSessions(ctx, filepath.Join(home, ".claude", "projects"), maxExternalClaude), nil
}

func scanClaudeSessions(ctx context.Context, projectsDir string, limit int) []agent.ExternalSession {
	dirs, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}
	type candidate struct {
		path  string
		id    string
		mtime time.Time
	}
	var cands []candidate
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(projectsDir, d.Name()))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), ".jsonl")
			if !sessionIDRE.MatchString(id) {
				continue
			}
			info, err := e.Info()
			if err != nil || info.Size() == 0 {
				continue
			}
			cands = append(cands, candidate{
				path:  filepath.Join(projectsDir, d.Name(), e.Name()),
				id:    id,
				mtime: info.ModTime(),
			})
		}
	}
	slices.SortFunc(cands, func(a, b candidate) int {
		return b.mtime.Compare(a.mtime)
	})
	if len(cands) > limit*2 {
		cands = cands[:limit*2]
	}
	out := make([]agent.ExternalSession, 0, min(len(cands), limit))
	for _, cand := range cands {
		if ctx.Err() != nil || len(out) >= limit {
			break
		}
		cwd, title := readClaudeSessionSummary(cand.path)
		if !filepath.IsAbs(cwd) {
			continue
		}
		out = append(out, agent.ExternalSession{
			Provider:   agent.Claude,
			ProviderID: cand.id,
			Title:      title,
			Cwd:        filepath.Clean(cwd),
			UpdatedAt:  cand.mtime,
		})
	}
	return out
}

func readClaudeSessionSummary(path string) (cwd, title string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 8<<10), maxClaudeHeaderScanLen)
	for lines := 0; lines < 40 && sc.Scan(); lines++ {
		var rec struct {
			Type        string `json:"type"`
			Cwd         string `json:"cwd"`
			IsMeta      bool   `json:"isMeta"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		if cwd == "" && rec.Cwd != "" {
			cwd = rec.Cwd
		}
		if title == "" && rec.Type == "user" && !rec.IsMeta && !rec.IsSidechain {
			title = extractClaudePromptTitle(rec.Message.Content)
		}
		if cwd != "" && title != "" {
			break
		}
	}
	return cwd, title
}

func extractClaudePromptTitle(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return cleanTitleLine(s)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		for _, b := range blocks {
			if b.Type == "text" {
				if t := cleanTitleLine(b.Text); t != "" {
					return t
				}
			}
		}
	}
	return ""
}

func cleanTitleLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "<") {
			continue
		}
		if r := []rune(t); len(r) > 60 {
			return string(r[:60]) + "…"
		}
		return t
	}
	return ""
}

// LoadExternalHistory reads historical messages and token usage from Claude
// Code's ~/.claude/projects/*/<providerID>.jsonl log file.
func (d *Driver) LoadExternalHistory(ctx context.Context, ext agent.ExternalSession) (agent.SessionHistory, error) {
	if !sessionIDRE.MatchString(ext.ProviderID) {
		return agent.SessionHistory{}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return agent.SessionHistory{}, nil
	}
	path := findClaudeSessionFile(filepath.Join(home, ".claude", "projects"), ext.ProviderID)
	if path == "" {
		return agent.SessionHistory{}, nil
	}
	return loadClaudeSessionHistory(path), nil
}

func findClaudeSessionFile(projectsDir, id string) string {
	dirs, err := os.ReadDir(projectsDir)
	if err != nil {
		return ""
	}
	name := id + ".jsonl"
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		p := filepath.Join(projectsDir, d.Name(), name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func loadClaudeSessionHistory(path string) agent.SessionHistory {
	f, err := os.Open(path)
	if err != nil {
		return agent.SessionHistory{}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 16<<10), maxClaudeLineLen)
	var (
		items   []agent.Item
		steps   []agent.Step
		tasks   []claudeTask
		toolIdx = map[string]int{}
		seq     int
		model   string
		usage   agent.Usage
	)
	for sc.Scan() {
		var rec struct {
			Type        string `json:"type"`
			IsMeta      bool   `json:"isMeta"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Model   string          `json:"model"`
				Content json.RawMessage `json:"content"`
				Usage   *struct {
					Input       int64 `json:"input_tokens"`
					CacheCreate int64 `json:"cache_creation_input_tokens"`
					CacheRead   int64 `json:"cache_read_input_tokens"`
					Output      int64 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.IsMeta || rec.IsSidechain {
			continue
		}
		switch rec.Type {
		case "user":
			var s string
			if json.Unmarshal(rec.Message.Content, &s) == nil {
				if t := strings.TrimSpace(s); t != "" && !strings.HasPrefix(t, "<command-") {
					seq++
					items = append(items, agent.Item{ID: fmt.Sprintf("cl-u-%d", seq), Kind: agent.ItemUser, Text: t})
				}
				continue
			}
			var blocks []struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				ToolUseID string          `json:"tool_use_id"`
				Content   json.RawMessage `json:"content"`
				IsError   bool            `json:"is_error"`
			}
			if json.Unmarshal(rec.Message.Content, &blocks) == nil {
				var userTexts []string
				for _, b := range blocks {
					switch b.Type {
					case "text":
						if t := strings.TrimSpace(b.Text); t != "" {
							userTexts = append(userTexts, t)
						}
					case "tool_result":
						if idx, ok := toolIdx[b.ToolUseID]; ok && idx < len(items) {
							if out := extractClaudeToolResult(b.Content); out != "" {
								items[idx].Text = out
							}
							if b.IsError {
								items[idx].Failed = true
							}
						}
					}
				}
				if len(userTexts) > 0 {
					seq++
					items = append(items, agent.Item{ID: fmt.Sprintf("cl-u-%d", seq), Kind: agent.ItemUser, Text: strings.Join(userTexts, "\n")})
				}
			}
		case "assistant":
			if rec.Message.Model != "" {
				model = rec.Message.Model
			}
			if u := rec.Message.Usage; u != nil {
				used := u.Input + u.CacheCreate + u.CacheRead
				if used > 0 {
					usage.ContextUsed = used
					if usage.ContextWindow == 0 {
						usage.ContextWindow = 200_000
					}
					if used > usage.ContextWindow {
						usage.ContextWindow = 1_000_000
					}
				}
				// Input holds every input token, cached ones too, as the live stream counts it.
				usage.Input += u.Input + u.CacheCreate + u.CacheRead
				usage.Cached += u.CacheRead
				usage.Output += u.Output
			}
			var blocks []struct {
				Type     string          `json:"type"`
				Text     string          `json:"text"`
				Thinking string          `json:"thinking"`
				ID       string          `json:"id"`
				Name     string          `json:"name"`
				Input    json.RawMessage `json:"input"`
			}
			if json.Unmarshal(rec.Message.Content, &blocks) != nil {
				continue
			}
			for _, b := range blocks {
				switch b.Type {
				case "thinking":
					if t := strings.TrimSpace(b.Thinking); t != "" {
						seq++
						items = append(items, agent.Item{ID: fmt.Sprintf("cl-t-%d", seq), Kind: agent.ItemThinking, Text: t})
					}
				case "tool_use":
					seq++
					title := strings.TrimSpace(b.Name)
					if title == "" {
						title = "Tool"
					}
					toolIdx[b.ID] = len(items)
					items = append(items, agent.Item{ID: fmt.Sprintf("cl-tl-%d", seq), Kind: agent.ItemTool, Title: title})
					if next, ok := applyClaudePlanTool(b.Name, b.Input, &tasks); ok {
						steps = next
					}
				case "text":
					if t := strings.TrimSpace(b.Text); t != "" {
						seq++
						items = append(items, agent.Item{ID: fmt.Sprintf("cl-a-%d", seq), Kind: agent.ItemAgent, Text: t})
					}
				}
			}
		}
	}
	total := len(items)
	if len(items) > maxClaudeImportedItems {
		items = items[len(items)-maxClaudeImportedItems:]
	}
	return agent.SessionHistory{Items: items, Steps: steps, Usage: usage, Model: model, Total: total}
}

func applyClaudePlanTool(name string, input json.RawMessage, tasks *[]claudeTask) ([]agent.Step, bool) {
	switch name {
	case "TodoWrite":
		var p struct {
			Todos []struct {
				Content    string `json:"content"`
				ActiveForm string `json:"activeForm"`
				Status     string `json:"status"`
			} `json:"todos"`
		}
		if json.Unmarshal(input, &p) != nil {
			return nil, false
		}
		steps := make([]agent.Step, 0, len(p.Todos))
		for _, td := range p.Todos {
			title := strings.TrimSpace(td.Content)
			if title == "" {
				title = strings.TrimSpace(td.ActiveForm)
			}
			if title == "" {
				continue
			}
			steps = append(steps, agent.Step{
				Title:  title,
				Status: agent.NormalizeStepStatus(td.Status),
			})
		}
		return steps, true
	case "TaskCreate":
		var p struct {
			Subject string `json:"subject"`
		}
		if json.Unmarshal(input, &p) != nil || strings.TrimSpace(p.Subject) == "" {
			return nil, false
		}
		id := fmt.Sprintf("%d", len(*tasks)+1)
		*tasks = append(*tasks, claudeTask{id: id, title: strings.TrimSpace(p.Subject), status: agent.StepPending})
		return claudeTasksToSteps(*tasks), true
	case "TaskUpdate":
		var p struct {
			TaskID  string `json:"taskId"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(input, &p) != nil || p.TaskID == "" {
			return nil, false
		}
		for i := range *tasks {
			if (*tasks)[i].id != p.TaskID {
				continue
			}
			if p.Status == "deleted" {
				*tasks = append((*tasks)[:i], (*tasks)[i+1:]...)
			} else {
				if strings.TrimSpace(p.Subject) != "" {
					(*tasks)[i].title = strings.TrimSpace(p.Subject)
				}
				if p.Status != "" {
					(*tasks)[i].status = agent.NormalizeStepStatus(p.Status)
				}
			}
			return claudeTasksToSteps(*tasks), true
		}
	}
	return nil, false
}

func claudeTasksToSteps(tasks []claudeTask) []agent.Step {
	steps := make([]agent.Step, 0, len(tasks))
	for _, t := range tasks {
		steps = append(steps, agent.Step{Title: t.title, Status: t.status})
	}
	return steps
}

func extractClaudeToolResult(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var out []string
		for _, p := range parts {
			if t := strings.TrimSpace(p.Text); t != "" {
				out = append(out, t)
			}
		}
		return strings.Join(out, "\n")
	}
	return ""
}
