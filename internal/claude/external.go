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
	"strconv"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

var (
	_ agent.SessionLister        = (*Driver)(nil)
	_ agent.SessionHistoryLoader = (*Driver)(nil)
)

const (
	maxClaudeHeaderScanLen   = 8 << 20
	maxClaudeHeaderScanLines = 80
	maxClaudeSummaryTailLen  = 64 << 10
	maxClaudeOversizedEdge   = 32 << 10
	maxClaudeLineLen         = 16 << 20
	maxClaudeImportedItems   = 400
)

var syntheticUserPrefixes = []string{
	"<command-",
	"<local-command-",
	"<task-notification>",
	"<system-reminder>",
	"<tools-used-before-summary>",
	"<side-sessions-event>",
}

func isSyntheticUserText(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return true
	}
	for _, p := range syntheticUserPrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func cleanClaudeUserText(s string) string {
	cleaned := strings.TrimSpace(stripSystemReminders(s))
	if isSyntheticUserText(cleaned) {
		return ""
	}
	return cleaned
}

func isSyntheticModel(m string) bool {
	return strings.TrimSpace(m) == "<synthetic>"
}

func inferClaudeContextWindow(model string) int64 {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "[1m]"):
		return 1_000_000
	case strings.HasPrefix(m, "claude-opus-5"), strings.HasPrefix(m, "claude-fable"):
		return 1_000_000
	default:
		return 200_000
	}
}

type claudeMsgUsage struct {
	input  int64
	cached int64
	output int64
}

// claudeUsageTracker deduplicates assistant token usage by message.id (using
// update-if-higher per message.id so multi-block JSONL records sharing one
// message.id are counted once) and resolves ContextWindow.
type claudeUsageTracker struct {
	byMsgID       map[string]claudeMsgUsage
	modelContext  map[string]int64
	maxContextWin int64
	usage         agent.Usage
}

func (t *claudeUsageTracker) add(msgID string, input, cacheCreate, cacheRead, output int64) {
	totalIn := input + cacheCreate + cacheRead
	if totalIn > 0 {
		t.usage.ContextUsed = totalIn
	}
	if msgID == "" {
		t.usage.Input += totalIn
		t.usage.Cached += cacheRead
		t.usage.Output += output
		return
	}
	if t.byMsgID == nil {
		t.byMsgID = map[string]claudeMsgUsage{}
	}
	prev, seen := t.byMsgID[msgID]
	if !seen {
		t.byMsgID[msgID] = claudeMsgUsage{input: totalIn, cached: cacheRead, output: output}
		t.usage.Input += totalIn
		t.usage.Cached += cacheRead
		t.usage.Output += output
		return
	}
	if totalIn > prev.input {
		t.usage.Input += totalIn - prev.input
		prev.input = totalIn
	}
	if cacheRead > prev.cached {
		t.usage.Cached += cacheRead - prev.cached
		prev.cached = cacheRead
	}
	if output > prev.output {
		t.usage.Output += output - prev.output
		prev.output = output
	}
	t.byMsgID[msgID] = prev
}

func (t *claudeUsageTracker) recordModelUsage(mu map[string]struct {
	ContextWindow int64 `json:"contextWindow"`
}) {
	if len(mu) == 0 {
		return
	}
	if t.modelContext == nil {
		t.modelContext = map[string]int64{}
	}
	for name, m := range mu {
		if m.ContextWindow <= 0 {
			continue
		}
		t.modelContext[name] = m.ContextWindow
		if m.ContextWindow > t.maxContextWin {
			t.maxContextWin = m.ContextWindow
		}
	}
}

func (t *claudeUsageTracker) finish(model string) agent.Usage {
	u := t.usage
	if u.ContextUsed > 0 {
		var cw int64
		if model != "" && t.modelContext != nil {
			cw = t.modelContext[model]
		}
		if cw == 0 {
			cw = t.maxContextWin
		}
		if cw == 0 {
			cw = inferClaudeContextWindow(model)
		}
		if u.ContextUsed > cw {
			cw = 1_000_000
		}
		u.ContextWindow = cw
	}
	return u
}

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

	var (
		promptTitle string
		aiTitle     string
		customTitle string
	)
	applyLine := func(line []byte) {
		var rec struct {
			Type                      string `json:"type"`
			Cwd                       string `json:"cwd"`
			IsMeta                    bool   `json:"isMeta"`
			IsSidechain               bool   `json:"isSidechain"`
			IsCompactSummary          bool   `json:"isCompactSummary"`
			IsVisibleInTranscriptOnly bool   `json:"isVisibleInTranscriptOnly"`
			CustomTitle               string `json:"customTitle"`
			AITitle                   string `json:"aiTitle"`
			Title                     string `json:"title"`
			Message                   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		if cwd == "" && rec.Cwd != "" {
			cwd = rec.Cwd
		}
		switch rec.Type {
		case "custom-title":
			if t := truncateTitle(firstNonEmpty(rec.CustomTitle, rec.Title)); t != "" {
				customTitle = t
			}
		case "ai-title":
			if t := truncateTitle(firstNonEmpty(rec.AITitle, rec.Title)); t != "" {
				aiTitle = t
			}
		case "user":
			if promptTitle == "" && !rec.IsMeta && !rec.IsSidechain && !rec.IsCompactSummary && !rec.IsVisibleInTranscriptOnly {
				promptTitle = extractClaudePromptTitle(rec.Message.Content)
			}
		}
	}

	r := bufio.NewReaderSize(f, 16<<10)
	var (
		reachedEOF bool
		bytesRead  int64
	)
	for lines := 0; lines < maxClaudeHeaderScanLines; lines++ {
		line, head, tail, oversized, n, eof := readBoundedLineWithEdges(r, maxClaudeHeaderScanLen, maxClaudeOversizedEdge)
		bytesRead += n
		if len(line) == 0 && !oversized && eof {
			reachedEOF = true
			break
		}
		if oversized {
			ocwd, otitle := extractOversizedSummaryFields(head, tail)
			if cwd == "" && ocwd != "" {
				cwd = ocwd
			}
			if promptTitle == "" && otitle != "" {
				promptTitle = otitle
			}
		} else if len(line) > 0 {
			applyLine(line)
		}
		if eof {
			reachedEOF = true
			break
		}
		if cwd != "" && promptTitle != "" && bytesRead > 256<<10 {
			break
		}
	}

	if !reachedEOF {
		if info, err := f.Stat(); err == nil && info.Size() > 0 {
			start := info.Size() - maxClaudeSummaryTailLen
			if start < 0 {
				start = 0
			}
			if _, err := f.Seek(start, io.SeekStart); err == nil {
				tailBytes, err := io.ReadAll(io.LimitReader(f, maxClaudeSummaryTailLen))
				if err == nil && len(tailBytes) > 0 {
					if start > 0 {
						if nl := bytes.IndexByte(tailBytes, '\n'); nl >= 0 {
							tailBytes = tailBytes[nl+1:]
						} else {
							tailBytes = nil
						}
					}
					for _, rawLine := range bytes.Split(tailBytes, []byte{'\n'}) {
						rawLine = bytes.TrimRight(rawLine, "\r")
						if len(rawLine) > 0 {
							applyLine(rawLine)
						}
					}
				}
			}
		}
	}

	return cwd, firstNonEmpty(customTitle, aiTitle, promptTitle)
}

// readBoundedLine reads one newline-delimited record up to maxBytes. If the
// line exceeds maxBytes, it discards the rest of that line cleanly so the
// caller can keep scanning subsequent lines instead of aborting with ErrTooLong.
func readBoundedLine(r *bufio.Reader, maxBytes int) (line []byte, oversized bool, eof bool) {
	line, _, _, oversized, _, eof = readBoundedLineWithEdges(r, maxBytes, 0)
	return line, oversized, eof
}

func readBoundedLineWithEdges(r *bufio.Reader, maxBytes, edgeBytes int) (line, head, tail []byte, oversized bool, total int64, eof bool) {
	var buf []byte
	appendTail := func(frag []byte) {
		if edgeBytes <= 0 || len(frag) == 0 {
			return
		}
		if len(frag) >= edgeBytes {
			tail = append(tail[:0], frag[len(frag)-edgeBytes:]...)
			return
		}
		if len(tail)+len(frag) > edgeBytes {
			keep := edgeBytes - len(frag)
			copy(tail, tail[len(tail)-keep:])
			tail = append(tail[:keep], frag...)
		} else {
			tail = append(tail, frag...)
		}
	}
	markOversized := func(frag []byte) {
		if edgeBytes > 0 {
			if len(buf) > edgeBytes {
				head = append([]byte(nil), buf[:edgeBytes]...)
				appendTail(buf[len(buf)-edgeBytes:])
			} else {
				head = append([]byte(nil), buf...)
				appendTail(buf)
			}
			appendTail(frag)
		}
		oversized = true
		buf = nil
	}
	for {
		frag, err := r.ReadSlice('\n')
		total += int64(len(frag))
		if err == bufio.ErrBufferFull {
			if !oversized {
				if len(buf)+len(frag) <= maxBytes {
					buf = append(buf, frag...)
				} else {
					markOversized(frag)
				}
			} else {
				appendTail(frag)
			}
			continue
		}
		if !oversized && len(frag) > 0 {
			if len(buf)+len(frag) <= maxBytes {
				buf = append(buf, frag...)
			} else {
				markOversized(frag)
			}
		} else if oversized && len(frag) > 0 {
			appendTail(frag)
		}
		if err == io.EOF {
			return bytes.TrimRight(buf, "\r\n"), head, bytes.TrimRight(tail, "\r\n"), oversized, total, true
		}
		if err != nil {
			return nil, nil, nil, false, total, true
		}
		return bytes.TrimRight(buf, "\r\n"), head, bytes.TrimRight(tail, "\r\n"), oversized, total, false
	}
}

func extractOversizedSummaryFields(head, tail []byte) (cwd, title string) {
	cwd = firstNonEmpty(extractJSONStringField(head, "cwd"), extractJSONStringField(tail, "cwd"))
	recType := firstNonEmpty(extractJSONStringField(head, "type"), extractJSONStringField(tail, "type"))
	if recType != "user" {
		return cwd, ""
	}
	for _, flag := range [][]byte{
		[]byte(`"isMeta":true`),
		[]byte(`"isSidechain":true`),
		[]byte(`"isCompactSummary":true`),
		[]byte(`"isVisibleInTranscriptOnly":true`),
	} {
		if bytes.Contains(head, flag) || bytes.Contains(tail, flag) {
			return cwd, ""
		}
	}
	for _, chunk := range [][]byte{head, tail} {
		if t := extractJSONStringField(chunk, "text"); t != "" {
			if cleaned := cleanClaudeUserText(t); cleaned != "" {
				if title = cleanTitleLine(cleaned); title != "" {
					return cwd, title
				}
			}
		}
	}
	return cwd, ""
}

func extractJSONStringField(buf []byte, key string) string {
	if len(buf) == 0 {
		return ""
	}
	needle := []byte(`"` + key + `"`)
	for off := 0; off < len(buf); {
		idx := bytes.Index(buf[off:], needle)
		if idx < 0 {
			return ""
		}
		pos := off + idx + len(needle)
		for pos < len(buf) && (buf[pos] == ' ' || buf[pos] == '\t') {
			pos++
		}
		if pos >= len(buf) || buf[pos] != ':' {
			off = pos
			continue
		}
		pos++
		for pos < len(buf) && (buf[pos] == ' ' || buf[pos] == '\t') {
			pos++
		}
		if pos >= len(buf) || buf[pos] != '"' {
			off = pos
			continue
		}
		var val string
		if err := json.NewDecoder(bytes.NewReader(buf[pos:])).Decode(&val); err == nil {
			return val
		}
		off = pos + 1
	}
	return ""
}

func extractClaudePromptTitle(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if cleaned := cleanClaudeUserText(s); cleaned != "" {
			return cleanTitleLine(cleaned)
		}
		return ""
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		for _, b := range blocks {
			if b.Type == "text" {
				if cleaned := cleanClaudeUserText(b.Text); cleaned != "" {
					if t := cleanTitleLine(cleaned); t != "" {
						return t
					}
				}
			}
		}
	}
	return ""
}

func truncateTitle(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

func cleanTitleLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "<") {
			continue
		}
		return truncateTitle(t)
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
	return loadClaudeSessionHistoryWithCwd(path, ext.Cwd), nil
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
	return loadClaudeSessionHistoryWithCwd(path, "")
}

func loadClaudeSessionHistoryWithCwd(path, cwd string) agent.SessionHistory {
	f, err := os.Open(path)
	if err != nil {
		return agent.SessionHistory{}
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 16<<10)
	roots := rootsOf(cwd)
	var (
		items   []agent.Item
		steps   []agent.Step
		tasks   claudeTaskList
		toolIdx = map[string]int{}
		seq     int
		model   string
		tracker claudeUsageTracker
	)
	for {
		line, oversized, eof := readBoundedLine(r, maxClaudeLineLen)
		if len(line) == 0 && !oversized && eof {
			break
		}
		if !oversized && len(line) > 0 {
			var rec struct {
				Type                      string `json:"type"`
				Cwd                       string `json:"cwd"`
				IsMeta                    bool   `json:"isMeta"`
				IsSidechain               bool   `json:"isSidechain"`
				IsCompactSummary          bool   `json:"isCompactSummary"`
				IsVisibleInTranscriptOnly bool   `json:"isVisibleInTranscriptOnly"`
				IsAPIErrorMessage         bool   `json:"isApiErrorMessage"`
				ModelUsage                map[string]struct {
					ContextWindow int64 `json:"contextWindow"`
				} `json:"modelUsage"`
				Message struct {
					ID      string          `json:"id"`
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
			if json.Unmarshal(line, &rec) == nil && !rec.IsMeta && !rec.IsSidechain && !rec.IsCompactSummary && !rec.IsVisibleInTranscriptOnly && !rec.IsAPIErrorMessage {
				if len(roots) == 0 && rec.Cwd != "" {
					roots = rootsOf(rec.Cwd)
				}
				if len(rec.ModelUsage) > 0 {
					tracker.recordModelUsage(rec.ModelUsage)
				}
				switch rec.Type {
				case "user":
					var s string
					if json.Unmarshal(rec.Message.Content, &s) == nil {
						if t := cleanClaudeUserText(s); t != "" {
							seq++
							items = append(items, agent.Item{ID: fmt.Sprintf("cl-u-%d", seq), Kind: agent.ItemUser, Text: t})
						}
					} else {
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
									if t := cleanClaudeUserText(b.Text); t != "" {
										userTexts = append(userTexts, t)
									}
								case "tool_result":
									if idx, ok := toolIdx[b.ToolUseID]; ok && idx < len(items) {
										if out := extractClaudeToolResult(b.Content); out != "" {
											items[idx].Text = clip(out)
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
					}
				case "assistant":
					if isSyntheticModel(rec.Message.Model) {
						break
					}
					if m := strings.TrimSpace(rec.Message.Model); m != "" {
						model = m
					}
					if u := rec.Message.Usage; u != nil {
						tracker.add(rec.Message.ID, u.Input, u.CacheCreate, u.CacheRead, u.Output)
					}
					var blocks []struct {
						Type     string          `json:"type"`
						Text     string          `json:"text"`
						Thinking string          `json:"thinking"`
						ID       string          `json:"id"`
						Name     string          `json:"name"`
						Input    json.RawMessage `json:"input"`
					}
					if json.Unmarshal(rec.Message.Content, &blocks) == nil {
						for _, b := range blocks {
							switch b.Type {
							case "thinking":
								if t := strings.TrimSpace(b.Thinking); t != "" {
									seq++
									items = append(items, agent.Item{ID: fmt.Sprintf("cl-t-%d", seq), Kind: agent.ItemThinking, Text: clip(t)})
								}
							case "tool_use":
								seq++
								title := strings.TrimSpace(toolTitle(b.Name, b.Input, roots...))
								if title == "" {
									title = firstNonEmpty(strings.TrimSpace(b.Name), "Tool")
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
			}
		}
		if eof {
			break
		}
	}
	total := len(items)
	if len(items) > maxClaudeImportedItems {
		items = slices.Clone(items[len(items)-maxClaudeImportedItems:])
	}
	return agent.SessionHistory{Items: items, Steps: steps, Usage: tracker.finish(model), Model: model, Total: total}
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

func applyClaudePlanTool(name string, input json.RawMessage, tasks *claudeTaskList) ([]agent.Step, bool) {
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
		tasks.nextID++
		id := strconv.Itoa(tasks.nextID)
		tasks.items = append(tasks.items, claudeTask{id: id, title: strings.TrimSpace(p.Subject), status: agent.StepPending})
		return claudeTasksToSteps(tasks.items), true
	case name == "TaskUpdate":
		var p struct {
			TaskID  string `json:"taskId"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(input, &p) != nil || p.TaskID == "" {
			return nil, false
		}
		for i := range tasks.items {
			if tasks.items[i].id != p.TaskID {
				continue
			}
			if p.Status == "deleted" {
				tasks.items = append(tasks.items[:i], tasks.items[i+1:]...)
			} else {
				if strings.TrimSpace(p.Subject) != "" {
					tasks.items[i].title = strings.TrimSpace(p.Subject)
				}
				if p.Status != "" {
					tasks.items[i].status = agent.NormalizeStepStatus(p.Status)
				}
			}
			return claudeTasksToSteps(tasks.items), true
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
			tasks.items = nil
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
					id:     strconv.Itoa(len(nextTasks) + 1),
					title:  title,
					status: agent.NormalizeStepStatus(it.Status),
				})
			}
			if len(nextTasks) > 0 {
				tasks.items = nextTasks
				if len(nextTasks) > tasks.nextID {
					tasks.nextID = len(nextTasks)
				}
				return claudeTasksToSteps(tasks.items), true
			}
			return nil, false
		}
		if len(tasks.items) == 0 {
			return nil, false
		}
		changed := false
		for _, idx := range p.Done {
			if idx >= 1 && idx <= len(tasks.items) {
				tasks.items[idx-1].status = agent.StepDone
				changed = true
			}
		}
		for _, idx := range p.Start {
			if idx >= 1 && idx <= len(tasks.items) {
				tasks.items[idx-1].status = agent.StepInProgress
				changed = true
			}
		}
		if p.Advance {
			lastActive := -1
			for i := range tasks.items {
				if tasks.items[i].status == agent.StepInProgress {
					tasks.items[i].status = agent.StepDone
					lastActive = i
					changed = true
				}
			}
			startFrom := lastActive + 1
			for i := startFrom; i < len(tasks.items); i++ {
				if tasks.items[i].status == agent.StepPending {
					tasks.items[i].status = agent.StepInProgress
					changed = true
					break
				}
			}
		}
		if changed {
			return claudeTasksToSteps(tasks.items), true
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
		return strings.TrimSpace(stripSystemReminders(s))
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ToolName string `json:"tool_name"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var out []string
		for _, p := range parts {
			switch p.Type {
			case "tool_reference":
				if name := strings.TrimSpace(p.ToolName); name != "" {
					out = append(out, name)
				}
			default:
				if t := strings.TrimSpace(stripSystemReminders(p.Text)); t != "" {
					out = append(out, t)
				}
			}
		}
		return strings.Join(out, "\n")
	}
	return ""
}
