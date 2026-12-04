package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

var _ agent.BackgroundTaskLoader = (*Driver)(nil)

type codexSubagent struct {
	seq  int
	info agent.BackgroundTask
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func normalizeCollabStatus(status string) string {
	switch status {
	case "pendingInit", "running":
		return "running"
	case "completed":
		return "completed"
	case "errored", "notFound":
		return "failed"
	case "interrupted", "shutdown":
		return "interrupted"
	default:
		return ""
	}
}

// trackSubagentLocked updates Codex native sub-agent tracking from
// collabAgentToolCall and subAgentActivity items and emits BackgroundTasks.
func (t *thread) trackSubagentLocked(w wireItem) {
	now := time.Now()
	changed := false
	switch w.Type {
	case "subAgentActivity":
		id := strings.TrimSpace(w.AgentThreadID)
		if id == "" {
			return
		}
		entry, ok := t.subagents[id]
		if !ok {
			t.subagentSeq++
			entry = codexSubagent{
				seq: t.subagentSeq,
				info: agent.BackgroundTask{
					ID:      id,
					Kind:    "subagent",
					Status:  "running",
					Started: now,
				},
			}
		}
		if name := shortAgentPath(w.AgentPath); name != "" {
			entry.info.Description = name
		} else if entry.info.Description == "" {
			entry.info.Description = shortThreadID(id)
		}
		if model := derefString(w.Model); model != "" {
			entry.info.Kind = model
		}
		switch w.Kind {
		case "started", "interacted":
			entry.info.Status = "running"
			if entry.info.Started.IsZero() {
				entry.info.Started = now
			}
			entry.info.Stopped = time.Time{}
		case "completed":
			entry.info.Status = "completed"
			entry.info.Stopped = now
		case "interrupted":
			entry.info.Status = "interrupted"
			entry.info.Stopped = now
		}
		t.subagents[id] = entry
		changed = true

	case "collabAgentToolCall":
		ids := orderedCollabIDs(w.ReceiverThreadIDs, w.AgentsStates)
		if len(ids) == 0 {
			return
		}
		prompt := derefString(w.Prompt)
		model := derefString(w.Model)
		for _, id := range ids {
			entry, ok := t.subagents[id]
			if !ok {
				t.subagentSeq++
				entry = codexSubagent{
					seq: t.subagentSeq,
					info: agent.BackgroundTask{
						ID:          id,
						Description: shortThreadID(id),
						Kind:        "subagent",
						Status:      "running",
						Started:     now,
					},
				}
			}
			if model != "" {
				entry.info.Kind = model
			}
			if prompt != "" {
				if w.Tool == "spawnAgent" || entry.info.Prompt == "" {
					entry.info.Prompt = prompt
				}
				if entry.info.Description == "" || entry.info.Description == shortThreadID(id) {
					if brief := firstLineSummary(prompt, 72); brief != "" {
						entry.info.Description = brief
					}
				}
			}
			if st, hasState := w.AgentsStates[id]; hasState {
				if norm := normalizeCollabStatus(st.Status); norm != "" {
					entry.info.Status = norm
					if agent.TaskEnded(norm) {
						if entry.info.Stopped.IsZero() {
							entry.info.Stopped = now
						}
					} else {
						entry.info.Stopped = time.Time{}
					}
				}
				if msg := derefString(st.Message); msg != "" {
					entry.info.Summary = firstLineSummary(msg, 160)
				}
			} else {
				switch w.Tool {
				case "spawnAgent", "resumeAgent", "followupTask", "sendInput", "sendMessage":
					if entry.info.Status == "" || w.Status == "inProgress" {
						entry.info.Status = "running"
						entry.info.Stopped = time.Time{}
					}
				case "closeAgent", "interruptAgent":
					if w.Status == "completed" && !agent.TaskEnded(entry.info.Status) {
						entry.info.Status = "interrupted"
						entry.info.Stopped = now
					}
				}
			}
			if w.Tool != "" {
				entry.info.LastTool = w.Tool
			}
			t.subagents[id] = entry
			changed = true
		}
	}
	if changed {
		t.emitSubagentsLocked()
	}
}

// forgetEndedSubagentsLocked drops finished sub-agents from prior turns when
// a new turn starts, keeping any that are still running.
func (t *thread) forgetEndedSubagentsLocked() {
	if len(t.subagents) == 0 {
		return
	}
	removed := false
	for id, entry := range t.subagents {
		if agent.TaskEnded(entry.info.Status) {
			delete(t.subagents, id)
			removed = true
		}
	}
	if removed {
		t.emitSubagentsLocked()
	}
}

// finishSubagentsLocked settles any still-running Codex sub-agents when the
// parent turn finishes so the session does not stay permanently stuck in a
// background-running state if Codex didn't emit a trailing terminal item.
func (t *thread) finishSubagentsLocked(endStatus agent.Status) {
	if len(t.subagents) == 0 {
		return
	}
	terminal := "completed"
	switch endStatus {
	case agent.StatusInterrupted:
		terminal = "interrupted"
	case agent.StatusFailed:
		terminal = "failed"
	}
	now := time.Now()
	changed := false
	for id, entry := range t.subagents {
		if !agent.TaskEnded(entry.info.Status) {
			entry.info.Status = terminal
			entry.info.Stopped = now
			t.subagents[id] = entry
			changed = true
		}
	}
	if changed {
		t.emitSubagentsLocked()
	}
}

func (t *thread) emitSubagentsLocked() {
	list := make([]codexSubagent, 0, len(t.subagents))
	for _, entry := range t.subagents {
		list = append(list, entry)
	}
	slices.SortFunc(list, func(a, b codexSubagent) int { return a.seq - b.seq })
	out := make([]agent.BackgroundTask, len(list))
	for i, entry := range list {
		out[i] = entry.info
	}
	t.emitLocked(agent.BackgroundTasks{Tasks: out})
}

// LoadBackgroundTask loads the live or completed transcript of a Codex native
// collaboration sub-agent thread via thread/read so clicking its row in the
// Background Tasks strip opens the full inspector modal.
func (d *Driver) LoadBackgroundTask(ctx context.Context, cwd, _ string, task agent.BackgroundTask) (agent.BackgroundTaskDetail, error) {
	detail := agent.BackgroundTaskDetail{
		TaskID: task.ID,
		Prompt: task.Prompt,
	}
	if strings.TrimSpace(task.ID) == "" {
		return detail, nil
	}
	c, err := d.client(ctx)
	if err != nil || c == nil {
		return detail, err
	}
	var res struct {
		Thread struct {
			Path  *string `json:"path"`
			Model string  `json:"model"`
			Turns []struct {
				Items []json.RawMessage `json:"items"`
			} `json:"turns"`
		} `json:"thread"`
	}
	if err := c.call(ctx, "thread/read", map[string]any{
		"threadId":     task.ID,
		"includeTurns": true,
	}, &res); err != nil {
		return detail, err
	}
	if res.Thread.Path != nil {
		detail.Path = strings.TrimSpace(*res.Thread.Path)
	}
	detail.Model = strings.TrimSpace(res.Thread.Model)
	if detail.Model == "" && task.Kind != "" && task.Kind != "subagent" {
		detail.Model = task.Kind
	}
	var items []agent.Item
	for ti, turn := range res.Thread.Turns {
		for i, raw := range turn.Items {
			var w historyWireItem
			if json.Unmarshal(raw, &w) != nil {
				continue
			}
			it, _, ok := w.transcriptItem(cwd)
			if !ok {
				continue
			}
			if it.ID == "" {
				it.ID = w.ID
			}
			if it.ID == "" {
				it.ID = fmt.Sprintf("%s-%d-%d", task.ID, ti, i)
			}
			if it.Kind == agent.ItemUser && detail.Prompt == "" {
				detail.Prompt = it.Text
			}
			items = append(items, it)
		}
	}
	detail.Items = items
	return detail, nil
}
