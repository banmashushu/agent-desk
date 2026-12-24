package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"agent-desk/internal/agent"
)

var _ agent.BackgroundTaskLoader = (*Driver)(nil)

const maxSubagentItems = 400

// LoadBackgroundTask reads the live or completed transcript.jsonl of an
// Antigravity subagent so clicking its row opens the full inspector modal.
func (d *Driver) LoadBackgroundTask(_ context.Context, _ string, providerID string, task agent.BackgroundTask) (agent.BackgroundTaskDetail, error) {
	detail := agent.BackgroundTaskDetail{
		TaskID: task.ID,
		Prompt: task.Prompt,
	}
	brainDir := ""
	if d != nil {
		brainDir = d.brainDir
	}
	path := resolveAntigravitySubagentPath(brainDir, providerID, task)
	if path == "" {
		return detail, nil
	}
	detail.Path = path
	parsed := loadAntigravitySubagentTranscript(path)
	parsed.TaskID = task.ID
	parsed.Path = path
	if parsed.Prompt == "" {
		parsed.Prompt = task.Prompt
	}
	return parsed, nil
}

func resolveAntigravitySubagentPath(brainDir, providerID string, task agent.BackgroundTask) string {
	if p := fileURIToPath(task.OutputFile); p != "" {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	if cand := antigravityTranscriptPath(brainDir, task.ID); cand != "" {
		if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
			return cand
		}
	}
	// Fallback when ACP omitted rawOutput and the background task has not yet
	// been rebound from toolCallId to conversationId: look up the launch in the
	// parent session's transcript.jsonl.
	if parentPath := antigravityTranscriptPath(brainDir, providerID); parentPath != "" {
		launches := parseParentSubagentLaunches(parentPath, brainDir)
		if launch, ok := matchParentLaunch(task, launches, nil, false); ok && launch.logPath != "" {
			if info, err := os.Stat(launch.logPath); err == nil && info.Mode().IsRegular() {
				return launch.logPath
			}
		}
	}
	return ""
}

func loadAntigravitySubagentTranscript(path string) agent.BackgroundTaskDetail {
	var detail agent.BackgroundTaskDetail
	f, err := os.Open(path)
	if err != nil {
		return detail
	}
	defer f.Close()

	var (
		items          []agent.Item
		pendingToolIdx []int
		seq            int
		usage          agent.Usage
	)
	forEachBoundedLine(f, maxTranscriptLineLen, func(line []byte) {
		var rec agyTranscriptRecord
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		switch rec.Type {
		case "SYSTEM_MESSAGE":
			if detail.Prompt == "" {
				if p := extractSubagentPrompt(rec.Content); p != "" {
					detail.Prompt = p
				}
			}
		case "PLANNER_RESPONSE":
			if rec.Model != "" && detail.Model == "" {
				detail.Model = rec.Model
			}
			if rec.InputTokens > 0 || rec.CacheReadTokens > 0 || rec.OutputTokens > 0 {
				used := rec.InputTokens + rec.CacheReadTokens
				if used > 0 {
					usage.ContextUsed = used
				}
				usage.Input += used
				usage.Cached += rec.CacheReadTokens
				usage.Output += rec.OutputTokens
			}
			if t := strings.TrimSpace(rec.Thinking); t != "" {
				seq++
				items = append(items, agent.Item{
					ID:   fmt.Sprintf("agy-sub-t-%d", seq),
					Kind: agent.ItemThinking,
					Text: t,
				})
			}
			pendingToolIdx = pendingToolIdx[:0]
			for _, tc := range rec.ToolCalls {
				if tc.Name == "send_message" {
					if msg := unquoteTranscriptArg(tc.Args["Message"]); msg != "" {
						seq++
						items = append(items, agent.Item{
							ID:   fmt.Sprintf("agy-sub-msg-%d", seq),
							Kind: agent.ItemAgent,
							Text: msg,
						})
						pendingToolIdx = append(pendingToolIdx, -1)
						continue
					}
				}
				seq++
				title := formatSubagentToolCall(tc.Name, tc.Args)
				pendingToolIdx = append(pendingToolIdx, len(items))
				items = append(items, agent.Item{
					ID:    fmt.Sprintf("agy-sub-tl-%d", seq),
					Kind:  agent.ItemTool,
					Title: title,
				})
			}
			if t := strings.TrimSpace(rec.Content); t != "" {
				seq++
				items = append(items, agent.Item{
					ID:   fmt.Sprintf("agy-sub-a-%d", seq),
					Kind: agent.ItemAgent,
					Text: t,
				})
			}
		case "GENERIC":
			// Tool outputs follow their PLANNER_RESPONSE tool_calls in order.
			if len(pendingToolIdx) > 0 {
				idx := pendingToolIdx[0]
				pendingToolIdx = pendingToolIdx[1:]
				if idx >= 0 && idx < len(items) {
					out := strings.TrimSpace(rec.Content)
					if len(out) > 16<<10 {
						out = truncateUTF8(out, 16<<10) + "\n…"
					}
					items[idx].Text = out
					if strings.EqualFold(rec.Status, "FAILED") || strings.EqualFold(rec.Status, "ERROR") {
						items[idx].Failed = true
					}
				}
			}
		}
	})
	if len(items) > maxSubagentItems {
		items = slices.Clone(items[len(items)-maxSubagentItems:])
	}
	detail.Items = items
	detail.Usage = usage
	return detail
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func extractSubagentPrompt(content string) string {
	if i := strings.Index(content, "content="); i >= 0 {
		body := content[i+len("content="):]
		if end := strings.Index(body, "\n</SYSTEM_MESSAGE>"); end >= 0 {
			body = body[:end]
		}
		return strings.TrimSpace(body)
	}
	return strings.TrimSpace(content)
}

func formatSubagentToolCall(name string, args map[string]any) string {
	for _, key := range []string{"toolSummary", "Path", "CommandLine", "query"} {
		if v := unquoteTranscriptArg(args[key]); v != "" {
			if name != "" && key != "toolSummary" {
				return name + ": " + v
			}
			return v
		}
	}
	if name == "" {
		return "Tool"
	}
	return name
}
