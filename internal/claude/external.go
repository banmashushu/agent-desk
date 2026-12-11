package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	maxClaudeHeaderScanLen   = 512 << 10
	maxClaudeHeaderScanLines = 80
	maxClaudeLineLen         = 4 << 20
	maxClaudeImportedItems   = 400
)

// ListExternal scans ~/.claude/projects/*/*.jsonl for Claude Code sessions so
// the user can import and resume them in agent-desk.
func (d *Driver) ListExternal(ctx context.Context) ([]agent.ExternalSession, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, nil
	}
	return scanClaudeSessions(ctx, filepath.Join(home, ".claude", "projects"), 0), nil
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
	capHint := len(cands)
	if limit > 0 && limit < capHint {
		capHint = limit
	}
	out := make([]agent.ExternalSession, 0, capHint)
	for _, cand := range cands {
		if ctx.Err() != nil || (limit > 0 && len(out) >= limit) {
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
	r := bufio.NewReaderSize(f, 16<<10)
	for lines := 0; lines < maxClaudeHeaderScanLines; lines++ {
		line, oversized, eof := readBoundedLine(r, maxClaudeHeaderScanLen)
		if len(line) == 0 && eof {
			break
		}
		if !oversized && len(line) > 0 {
			var rec struct {
				Type        string `json:"type"`
				Cwd         string `json:"cwd"`
				IsMeta      bool   `json:"isMeta"`
				IsSidechain bool   `json:"isSidechain"`
				Message     struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &rec) == nil {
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
		}
		if eof {
			break
		}
	}
	return cwd, title
}

// readBoundedLine reads one newline-delimited record up to maxBytes. If the
// line exceeds maxBytes, it discards the rest of that line cleanly so the
// caller can keep scanning subsequent lines instead of aborting with ErrTooLong.
func readBoundedLine(r *bufio.Reader, maxBytes int) (line []byte, oversized bool, eof bool) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			if !oversized {
				if len(buf)+len(frag) <= maxBytes {
					buf = append(buf, frag...)
				} else {
					oversized = true
					buf = nil
				}
			}
			continue
		}
		if !oversized && len(frag) > 0 {
			if len(buf)+len(frag) <= maxBytes {
				buf = append(buf, frag...)
			} else {
				oversized = true
				buf = nil
			}
		}
		if err == io.EOF {
			return bytes.TrimRight(buf, "\r\n"), oversized, true
		}
		if err != nil {
			return nil, false, true
		}
		return bytes.TrimRight(buf, "\r\n"), oversized, false
	}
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

func isClaudeUpdatePlanTool(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == "update_plan" ||
		strings.HasSuffix(n, "__update_plan") ||
		strings.HasSuffix(n, ".update_plan") ||
		strings.HasSuffix(n, "/update_plan")
}

type flexInts []int

func (f *flexInts) UnmarshalJSON(data []byte) error {
	var list []int
	if err := json.Unmarshal(data, &list); err == nil {
		*f = list
		return nil
	}
	var single int
	if err := json.Unmarshal(data, &single); err == nil {
		*f = []int{single}
		return nil
	}
	return nil
}

func applyClaudePlanTool(name string, input json.RawMessage, tasks *[]claudeTask) ([]agent.Step, bool) {
	switch {
	case name == "TodoWrite":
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
	case name == "TaskCreate":
		var p struct {
			Subject string `json:"subject"`
		}
		if json.Unmarshal(input, &p) != nil || strings.TrimSpace(p.Subject) == "" {
			return nil, false
		}
		id := fmt.Sprintf("%d", len(*tasks)+1)
		*tasks = append(*tasks, claudeTask{id: id, title: strings.TrimSpace(p.Subject), status: agent.StepPending})
		return claudeTasksToSteps(*tasks), true
	case name == "TaskUpdate":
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
	case isClaudeUpdatePlanTool(name):
		type planEntry struct {
			Content    string `json:"content"`
			Title      string `json:"title"`
			Step       string `json:"step"`
			Text       string `json:"text"`
			ActiveForm string `json:"activeForm"`
			Status     string `json:"status"`
		}
		var p struct {
			Items   []planEntry `json:"items"`
			Plan    []planEntry `json:"plan"`
			Steps   []planEntry `json:"steps"`
			Todos   []planEntry `json:"todos"`
			Advance bool        `json:"advance"`
			Done    flexInts    `json:"done"`
			Start   flexInts    `json:"start"`
			Clear   bool        `json:"clear"`
		}
		if json.Unmarshal(input, &p) != nil {
			return nil, false
		}
		if p.Clear {
			*tasks = nil
			return []agent.Step{}, true
		}
		rawItems := p.Items
		if len(rawItems) == 0 {
			rawItems = p.Plan
		}
		if len(rawItems) == 0 {
			rawItems = p.Steps
		}
		if len(rawItems) == 0 {
			rawItems = p.Todos
		}
		if len(rawItems) > 0 {
			nextTasks := make([]claudeTask, 0, len(rawItems))
			for _, it := range rawItems {
				title := firstTrimmed(it.Content, it.Title, it.Step, it.Text, it.ActiveForm)
				if title == "" {
					continue
				}
				nextTasks = append(nextTasks, claudeTask{
					id:     fmt.Sprintf("%d", len(nextTasks)+1),
					title:  title,
					status: agent.NormalizeStepStatus(it.Status),
				})
			}
			if len(nextTasks) > 0 {
				*tasks = nextTasks
				return claudeTasksToSteps(*tasks), true
			}
			return nil, false
		}
		if len(*tasks) == 0 {
			return nil, false
		}
		changed := false
		for _, idx := range p.Done {
			if idx >= 1 && idx <= len(*tasks) {
				(*tasks)[idx-1].status = agent.StepDone
				changed = true
			}
		}
		for _, idx := range p.Start {
			if idx >= 1 && idx <= len(*tasks) {
				(*tasks)[idx-1].status = agent.StepInProgress
				changed = true
			}
		}
		if p.Advance {
			lastActive := -1
			for i := range *tasks {
				if (*tasks)[i].status == agent.StepInProgress {
					(*tasks)[i].status = agent.StepDone
					lastActive = i
					changed = true
				}
			}
			startFrom := lastActive + 1
			for i := startFrom; i < len(*tasks); i++ {
				if (*tasks)[i].status == agent.StepPending {
					(*tasks)[i].status = agent.StepInProgress
					changed = true
					break
				}
			}
		}
		if changed {
			return claudeTasksToSteps(*tasks), true
		}
	}
	return nil, false
}

func firstTrimmed(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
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
