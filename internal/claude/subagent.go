package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agent-desk/internal/agent"
)

var _ agent.BackgroundTaskLoader = (*Driver)(nil)

const (
	maxSubagentItems    = 400
	maxRawTaskOutputLen = 256 << 10
)

// LoadBackgroundTask loads the live or completed transcript/output for a
// Claude Code subagent or background shell task.
func (d *Driver) LoadBackgroundTask(_ context.Context, cwd, providerID string, task agent.BackgroundTask) (agent.BackgroundTaskDetail, error) {
	detail := agent.BackgroundTaskDetail{
		TaskID: task.ID,
		Prompt: task.Prompt,
	}
	path := resolveBackgroundTaskPath(cwd, providerID, task)
	if path == "" {
		return detail, nil
	}
	detail.Path = path
	if strings.HasSuffix(strings.ToLower(path), ".jsonl") {
		parsed := loadClaudeSubagentTranscript(path, cwd)
		parsed.TaskID = task.ID
		parsed.Path = path
		if parsed.Prompt == "" {
			parsed.Prompt = task.Prompt
		}
		return parsed, nil
	}
	raw, err := readTailBytes(path, maxRawTaskOutputLen)
	if err != nil {
		return detail, err
	}
	detail.RawOutput = strings.TrimSpace(string(raw))
	return detail, nil
}

func resolveBackgroundTaskPath(cwd, providerID string, task agent.BackgroundTask) string {
	if p := strings.TrimSpace(task.OutputFile); p != "" {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	if task.ID == "" || strings.ContainsAny(task.ID, `/\`) {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return findClaudeSubagentFile(filepath.Join(home, ".claude", "projects"), cwd, providerID, task.ID)
}

func findClaudeSubagentFile(projectsDir, cwd, providerID, taskID string) string {
	fileName := "agent-" + taskID + ".jsonl"
	// Fast path 1: encoded cwd + providerID.
	if cwd != "" && providerID != "" {
		enc := encodeClaudeProjectDir(cwd)
		cand := filepath.Join(projectsDir, enc, providerID, "subagents", fileName)
		if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
			return cand
		}
	}
	projDirs, err := os.ReadDir(projectsDir)
	if err != nil {
		return ""
	}
	// Fast path 2: any project dir with matching providerID.
	if providerID != "" {
		for _, d := range projDirs {
			if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
				continue
			}
			cand := filepath.Join(projectsDir, d.Name(), providerID, "subagents", fileName)
			if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
				return cand
			}
		}
	}
	// Fallback 3: scan session subagent directories across projects for agent-<taskID>.jsonl.
	for _, d := range projDirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(projectsDir, d.Name()))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			cand := filepath.Join(projectsDir, d.Name(), e.Name(), "subagents", fileName)
			if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
				return cand
			}
		}
	}
	return ""
}

func encodeClaudeProjectDir(cwd string) string {
	clean := filepath.Clean(cwd)
	var b strings.Builder
	for _, r := range clean {
		switch r {
		case '/', '\\', '.':
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func loadClaudeSubagentTranscript(path, cwd string) agent.BackgroundTaskDetail {
	var detail agent.BackgroundTaskDetail
	var fallbackModel string
	// Read optional sibling .meta.json for model metadata.
	// Prefer explicit meta.Model over meta.PickedEffortModel, and let
	// non-synthetic assistant record models win when meta.Model is empty.
	metaPath := strings.TrimSuffix(path, ".jsonl") + ".meta.json"
	if data, err := os.ReadFile(metaPath); err == nil {
		var meta struct {
			Model             string `json:"model"`
			PickedEffortModel string `json:"pickedEffortModel"`
		}
		if json.Unmarshal(data, &meta) == nil {
			if m := strings.TrimSpace(meta.Model); m != "" && !isSyntheticModel(m) {
				detail.Model = m
			}
			if m := strings.TrimSpace(meta.PickedEffortModel); m != "" && !isSyntheticModel(m) {
				fallbackModel = m
			}
		}
	}
	f, err := os.Open(path)
	if err != nil {
		if detail.Model == "" {
			detail.Model = fallbackModel
		}
		return detail
	}
	defer f.Close()

	roots := rootsOf(cwd)
	r := bufio.NewReaderSize(f, 16<<10)

	var (
		items   []agent.Item
		toolIdx = map[string]int{}
		seq     int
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
				IsMeta                    bool   `json:"isMeta"`
				IsCompactSummary          bool   `json:"isCompactSummary"`
				IsVisibleInTranscriptOnly bool   `json:"isVisibleInTranscriptOnly"`
				IsAPIErrorMessage         bool   `json:"isApiErrorMessage"`
				Cwd                       string `json:"cwd"`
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
			if json.Unmarshal(line, &rec) == nil && !rec.IsMeta && !rec.IsCompactSummary && !rec.IsVisibleInTranscriptOnly && !rec.IsAPIErrorMessage {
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
						t := cleanClaudeUserText(s)
						if t != "" {
							if detail.Prompt == "" {
								detail.Prompt = t
							} else {
								seq++
								items = append(items, agent.Item{ID: fmt.Sprintf("sub-u-%d", seq), Kind: agent.ItemUser, Text: t})
							}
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
								joined := strings.Join(userTexts, "\n")
								if detail.Prompt == "" {
									detail.Prompt = joined
								} else {
									seq++
									items = append(items, agent.Item{ID: fmt.Sprintf("sub-u-%d", seq), Kind: agent.ItemUser, Text: joined})
								}
							}
						}
					}
				case "assistant":
					if isSyntheticModel(rec.Message.Model) {
						break
					}
					if m := strings.TrimSpace(rec.Message.Model); m != "" && detail.Model == "" {
						detail.Model = m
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
									items = append(items, agent.Item{ID: fmt.Sprintf("sub-t-%d", seq), Kind: agent.ItemThinking, Text: clip(t)})
								}
							case "tool_use":
								// Claude Code subagents deliver their final structured report via SubagentHandback.
								if b.Name == "SubagentHandback" {
									var hb struct {
										Message string `json:"message"`
									}
									if json.Unmarshal(b.Input, &hb) == nil && strings.TrimSpace(hb.Message) != "" {
										seq++
										items = append(items, agent.Item{ID: fmt.Sprintf("sub-hb-%d", seq), Kind: agent.ItemAgent, Text: strings.TrimSpace(hb.Message)})
										continue
									}
								}
								seq++
								title := toolTitle(b.Name, b.Input, roots...)
								if strings.TrimSpace(title) == "" {
									title = firstNonEmpty(b.Name, "Tool")
								}
								toolIdx[b.ID] = len(items)
								items = append(items, agent.Item{ID: fmt.Sprintf("sub-tl-%d", seq), Kind: agent.ItemTool, Title: title})
							case "text":
								if t := strings.TrimSpace(b.Text); t != "" {
									seq++
									items = append(items, agent.Item{ID: fmt.Sprintf("sub-a-%d", seq), Kind: agent.ItemAgent, Text: t})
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
	if detail.Model == "" {
		detail.Model = fallbackModel
	}
	if len(items) > maxSubagentItems {
		items = slices.Clone(items[len(items)-maxSubagentItems:])
	}
	detail.Items = items
	detail.Usage = tracker.finish(detail.Model)
	return detail
}

func readTailBytes(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size > maxBytes {
		if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}
