package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/agent"
)

var _ agent.SessionHistoryLoader = (*Driver)(nil)

const maxImportedItems = 400

type historyCollector struct {
	mu      sync.Mutex
	items   []agent.Item
	steps   []agent.Step
	toolIdx map[string]int
	tools   map[string]toolState
	curKind agent.ItemKind
	hasCur  bool
	curBuf  strings.Builder
	seq     int
	usage   agent.Usage
}

func newHistoryCollector() *historyCollector {
	return &historyCollector{
		toolIdx: map[string]int{},
		tools:   map[string]toolState{},
	}
}

func (c *Client) registerLoader(id string, h *historyCollector) {
	c.mu.Lock()
	c.loaders[id] = h
	c.mu.Unlock()
}

func (c *Client) unregisterLoader(id string, h *historyCollector) {
	c.mu.Lock()
	if c.loaders[id] == h {
		delete(c.loaders, id)
	}
	c.mu.Unlock()
}

func (c *Client) loader(id string) *historyCollector {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loaders[id]
}

func (h *historyCollector) onUpdate(raw json.RawMessage) {
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return
	}
	switch head.SessionUpdate {
	case "user_message_chunk":
		h.appendChunk(raw, agent.ItemUser)
	case "agent_thought_chunk":
		h.appendChunk(raw, agent.ItemThinking)
	case "agent_message_chunk":
		h.appendChunk(raw, agent.ItemAgent)
	case "tool_call", "tool_call_update":
		h.recordTool(raw)
	case "plan":
		if steps, ok := parseACPPlanUpdate(raw); ok {
			h.mu.Lock()
			h.steps = steps
			h.mu.Unlock()
		}
	case "usage_update":
		var p struct {
			Used int64 `json:"used"`
			Size int64 `json:"size"`
		}
		if json.Unmarshal(raw, &p) == nil && p.Size > 0 {
			h.mu.Lock()
			h.usage.ContextUsed = p.Used
			h.usage.ContextWindow = p.Size
			h.mu.Unlock()
		}
	}
}

func (h *historyCollector) appendChunk(raw json.RawMessage, kind agent.ItemKind) {
	var p struct {
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Content.Text == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hasCur && h.curKind != kind {
		h.flushLocked()
	}
	h.curKind = kind
	h.hasCur = true
	h.curBuf.WriteString(p.Content.Text)
}

func (h *historyCollector) recordTool(raw json.RawMessage) {
	var p struct {
		ToolCallID string          `json:"toolCallId"`
		Name       string          `json:"name"`
		Title      string          `json:"title"`
		Status     string          `json:"status"`
		Args       json.RawMessage `json:"args"`
		RawInput   json.RawMessage `json:"rawInput"`
		RawOutput  json.RawMessage `json:"rawOutput"`
		Content    json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &p) != nil || p.ToolCallID == "" {
		return
	}
	rawInput := p.RawInput
	if isEmptyJSON(rawInput) {
		rawInput = p.Args
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tools == nil {
		h.tools = map[string]toolState{}
	}
	st := h.tools[p.ToolCallID]
	if name := strings.TrimSpace(p.Name); name != "" {
		st.name = name
	}
	if title := formatToolTitle(st.name, p.Title, rawInput); title != "" {
		if strings.TrimSpace(p.Title) != "" || st.title == "" || title != st.name {
			st.title = title
		}
	}
	st.steps = st.steps || isStepsTool(st.name, p.Title) || isStepsTool(st.name, st.title)
	h.tools[p.ToolCallID] = st

	if st.steps && !isEmptyJSON(rawInput) {
		if steps := parseStepsFromToolInput(rawInput); len(steps) > 0 {
			h.steps = steps
		}
	}
	h.flushLocked()
	out := clipToolText(extractToolOutputs(p.RawOutput, p.Content))
	if idx, ok := h.toolIdx[p.ToolCallID]; ok && idx < len(h.items) {
		if st.title != "" {
			h.items[idx].Title = st.title
		}
		if out != "" {
			h.items[idx].Text = out
		}
		if p.Status == "failed" {
			h.items[idx].Failed = true
		}
		return
	}
	h.seq++
	h.toolIdx[p.ToolCallID] = len(h.items)
	h.items = append(h.items, agent.Item{
		ID:     fmt.Sprintf("hist-tool-%d", h.seq),
		Kind:   agent.ItemTool,
		Title:  st.title,
		Text:   out,
		Failed: p.Status == "failed",
	})
}

func (h *historyCollector) flushLocked() {
	if !h.hasCur {
		return
	}
	text := strings.TrimSpace(h.curBuf.String())
	h.curBuf.Reset()
	h.hasCur = false
	if text == "" {
		return
	}
	h.seq++
	h.items = append(h.items, agent.Item{
		ID:   fmt.Sprintf("hist-%d", h.seq),
		Kind: h.curKind,
		Text: text,
	})
}

// finish is the newest items, how many there are in all, steps, and usage.
func (h *historyCollector) finish() ([]agent.Item, int, []agent.Step, agent.Usage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.flushLocked()
	items := h.items
	total := len(items)
	if len(items) > maxImportedItems {
		items = items[len(items)-maxImportedItems:]
	}
	return append([]agent.Item(nil), items...), total, append([]agent.Step(nil), h.steps...), h.usage
}

// LoadExternalHistory replays an existing Antigravity conversation via ACP
// session/load to populate the transcript and context usage on import.
func (d *Driver) LoadExternalHistory(ctx context.Context, ext agent.ExternalSession) (agent.SessionHistory, error) {
	if ext.ProviderID == "" {
		return agent.SessionHistory{}, nil
	}
	c, err := d.getClient(ctx)
	if err != nil {
		return agent.SessionHistory{}, err
	}
	col := newHistoryCollector()
	c.registerLoader(ext.ProviderID, col)
	defer c.unregisterLoader(ext.ProviderID, col)

	var res acpSessionMeta
	if err := c.call(ctx, "session/load", map[string]any{
		"sessionId":  ext.ProviderID,
		"cwd":        ext.Cwd,
		"mcpServers": []any{},
	}, &res); err != nil {
		return agent.SessionHistory{}, err
	}
	// Close the temporary loaded session if not actively owned by an open acpSession.
	if c.session(ext.ProviderID) == nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.call(closeCtx, "session/close", map[string]any{"sessionId": ext.ProviderID}, nil)
		cancel()
	}
	items, total, steps, usage := col.finish()
	model := ""
	if res.Models != nil {
		model = res.Models.CurrentModelID
	}
	return agent.SessionHistory{Items: items, Steps: steps, Usage: usage, Model: model, Total: total}, nil
}
