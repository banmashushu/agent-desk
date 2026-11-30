package antigravity

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

type pipeRWC struct {
	io.Reader
	io.WriteCloser
	closeR func() error
}

func (p pipeRWC) Close() error {
	_ = p.WriteCloser.Close()
	return p.closeR()
}

type mockACP struct {
	t   *testing.T
	r   *bufio.Scanner
	w   io.WriteCloser
	wmu sync.Mutex
}

func newMockPair(t *testing.T) (*Client, *mockACP) {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	client := NewClient(pipeRWC{Reader: s2cR, WriteCloser: c2sW, closeR: s2cR.Close}, Options{})
	srv := &mockACP{t: t, r: bufio.NewScanner(c2sR), w: s2cW}
	t.Cleanup(func() {
		_ = client.Close()
		_ = s2cW.Close()
		_ = c2sR.Close()
	})
	return client, srv
}

func (m *mockACP) read() map[string]any {
	m.t.Helper()
	if !m.r.Scan() {
		m.t.Fatalf("mock ACP EOF: %v", m.r.Err())
	}
	var msg map[string]any
	if err := json.Unmarshal(m.r.Bytes(), &msg); err != nil {
		m.t.Fatalf("bad json from client: %v", err)
	}
	return msg
}

func (m *mockACP) send(v any) {
	m.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		m.t.Fatal(err)
	}
	m.wmu.Lock()
	defer m.wmu.Unlock()
	if _, err := m.w.Write(append(b, '\n')); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mockACP) reply(req map[string]any, result any) {
	m.send(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
}

func (m *mockACP) notify(method string, params any) {
	m.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func TestACPSessionTurnThinkingToolApprovalAndImport(t *testing.T) {
	c, srv := newMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Initialize handshake.
	initDone := make(chan error, 1)
	go func() { initDone <- c.Initialize(ctx, "0.1.0") }()
	req := srv.read()
	if req["method"] != "initialize" {
		t.Fatalf("method = %v", req["method"])
	}
	srv.reply(req, map[string]any{"protocolVersion": 1})
	if err := <-initDone; err != nil {
		t.Fatal(err)
	}

	drv := NewDriver(func(context.Context) (*Client, error) { return c, nil })

	// Start a session with MCP + permission + model.
	events := make(chan agent.Event, 32)
	startDone := make(chan agent.Session, 1)
	startErr := make(chan error, 1)
	go func() {
		s, err := drv.Start(ctx, agent.StartOptions{
			Cwd:        "/repo/app",
			Permission: agent.PermissionEdit,
			Model:      "gemini-4-neon",
			Effort:     "high",
			MCP:        &agent.MCPServer{Name: "desk", URL: "http://127.0.0.1:9/mcp", Token: "tok"},
			OnEvent:    func(ev agent.Event) { events <- ev },
		})
		if err != nil {
			startErr <- err
			return
		}
		startDone <- s
	}()

	req = srv.read()
	if req["method"] != "session/new" {
		t.Fatalf("method = %v", req["method"])
	}
	srv.reply(req, map[string]any{
		"sessionId": "acp-1",
		"models": map[string]any{
			"currentModelId": "gemini-4-neon-high",
		},
		"configOptions": []map[string]any{
			{
				"id": "model", "category": "model", "currentValue": "gemini-4-neon",
				"options": []map[string]any{
					{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
					{"value": "claude-opus-5-5", "name": "Claude Opus 5.5"},
				},
			},
			{
				"id": "thought_level", "category": "thought_level", "currentValue": "high",
				"options": []map[string]any{
					{"value": "low", "name": "Low"},
					{"value": "high", "name": "High"},
				},
			},
		},
	})
	// Initial set_mode + set_config_option (model & thought_level).
	for _, wantMethod := range []string{"session/set_mode", "session/set_config_option", "session/set_config_option"} {
		r := srv.read()
		if r["method"] != wantMethod {
			t.Fatalf("got method %v, want %s", r["method"], wantMethod)
		}
		srv.reply(r, map[string]any{})
	}

	var sess agent.Session
	select {
	case err := <-startErr:
		t.Fatal(err)
	case sess = <-startDone:
	}

	// Verify Models() cached from session/new.
	models, err := drv.Models(ctx)
	if err != nil || len(models) != 2 || models[0].ID != "gemini-4-neon" || len(models[0].Efforts) != 2 || !models[0].IsDefault {
		t.Fatalf("models = %+v, err=%v", models, err)
	}

	// Verify available_commands_update populates Skills().
	srv.notify("session/update", map[string]any{
		"sessionId": "acp-1",
		"update": map[string]any{
			"sessionUpdate": "available_commands_update",
			"availableCommands": []map[string]any{
				{"name": "plan", "description": "Plan before coding"},
			},
		},
	})

	// Send a turn that streams thinking, a tool call with approval, usage, and text.
	if err := sess.Send(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	promptReq := srv.read()
	if promptReq["method"] != "session/prompt" {
		t.Fatalf("method = %v", promptReq["method"])
	}
	srv.notify("session/update", map[string]any{
		"sessionId": "acp-1",
		"update": map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "thinking..."},
		},
	})
	srv.notify("session/update", map[string]any{
		"sessionId": "acp-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc-1",
			"name":          "run_command",
			"title":         "echo hi",
			"status":        "in_progress",
		},
	})
	// Ask permission from server.
	srv.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      "perm-1",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "acp-1",
			"toolCall": map[string]any{
				"toolCallId": "tc-1",
				"name":       "run_command",
				"title":      "echo hi",
				"kind":       "execute",
			},
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		},
	})

	// Wait for ApprovalRequested and allow it.
	var sawThinking, sawToolStart bool
	for {
		ev := <-events
		switch e := ev.(type) {
		case agent.ItemStarted:
			if e.Item.Kind == agent.ItemThinking {
				sawThinking = true
			}
			if e.Item.Kind == agent.ItemTool && e.Item.Title == "echo hi" {
				sawToolStart = true
			}
		case agent.ApprovalRequested:
			if e.Approval.Kind != agent.ApprovalCommand || e.Approval.Title != "echo hi" || !e.Approval.Offers(agent.Allow) || !e.Approval.Offers(agent.Deny) {
				t.Fatalf("approval = %+v", e.Approval)
			}
			if err := sess.Respond(e.Approval.ID, agent.Allow); err != nil {
				t.Fatal(err)
			}
			goto approved
		}
	}
approved:
	permResp := srv.read()
	outcome := permResp["result"].(map[string]any)["outcome"].(map[string]any)
	if outcome["optionId"] != "allow" {
		t.Fatalf("perm outcome = %v", outcome)
	}

	srv.notify("session/update", map[string]any{
		"sessionId": "acp-1",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "tc-1",
			"status":        "completed",
			"rawOutput":     map[string]any{"output": "hi"},
		},
	})
	srv.notify("session/update", map[string]any{
		"sessionId": "acp-1",
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "Done!"},
		},
	})
	srv.notify("session/update", map[string]any{
		"sessionId": "acp-1",
		"update": map[string]any{
			"sessionUpdate": "usage_update",
			"used":          12000,
			"size":          1048576,
		},
	})
	srv.reply(promptReq, map[string]any{
		"stopReason": "end_turn",
		"usage":      map[string]any{"inputTokens": 1000, "outputTokens": 50, "cachedReadTokens": 200},
	})

	var sawToolDone, sawAgentDone, sawContext, sawTurnDone bool
	for !sawTurnDone {
		ev := <-events
		switch e := ev.(type) {
		case agent.ItemCompleted:
			if e.Item.Kind == agent.ItemTool && e.Item.Text == "hi" {
				sawToolDone = true
			}
			if e.Item.Kind == agent.ItemAgent && e.Item.Text == "Done!" {
				sawAgentDone = true
			}
		case agent.UsageReported:
			if e.Usage.ContextWindow == 1048576 && e.Usage.ContextUsed == 12000 {
				sawContext = true
			}
		case agent.TurnEnded:
			if e.Status != agent.StatusDone {
				t.Fatalf("turn status = %v (%s)", e.Status, e.Message)
			}
			sawTurnDone = true
		}
	}
	if !sawThinking || !sawToolStart || !sawToolDone || !sawAgentDone || !sawContext {
		t.Fatalf("flags: thinking=%v toolStart=%v toolDone=%v agentDone=%v ctx=%v",
			sawThinking, sawToolStart, sawToolDone, sawAgentDone, sawContext)
	}

	// ListExternal via session/list.
	listCh := make(chan []agent.ExternalSession, 1)
	go func() {
		l, _ := drv.ListExternal(ctx)
		listCh <- l
	}()
	listReq := srv.read()
	if listReq["method"] != "session/list" {
		t.Fatalf("method = %v", listReq["method"])
	}
	srv.reply(listReq, map[string]any{
		"sessions": []map[string]any{
			{"sessionId": "ext-1", "cwd": "/repo/app", "title": "Saved chat", "updatedAt": "2026-11-30T06:00:00Z"},
		},
	})
	ext := <-listCh
	if len(ext) != 1 || ext[0].Provider != agent.Antigravity || ext[0].ProviderID != "ext-1" || ext[0].Title != "Saved chat" {
		t.Fatalf("external = %+v", ext)
	}

	// Skills includes server command "plan".
	skills, err := drv.Skills(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	foundPlan := false
	for _, sk := range skills {
		if sk.Name == "plan" {
			foundPlan = true
		}
	}
	if !foundPlan {
		t.Fatalf("skills missing plan: %+v", skills)
	}

	// LoadExternalHistory replays historical updates and usage via session/load.
	histCh := make(chan agent.SessionHistory, 1)
	histErr := make(chan error, 1)
	go func() {
		h, err := drv.LoadExternalHistory(ctx, agent.ExternalSession{Provider: agent.Antigravity, ProviderID: "ext-1", Cwd: "/repo/app"})
		if err != nil {
			histErr <- err
			return
		}
		histCh <- h
	}()
	loadReq := srv.read()
	if loadReq["method"] != "session/load" {
		t.Fatalf("method = %v, want session/load", loadReq["method"])
	}
	srv.notify("session/update", map[string]any{
		"sessionId": "ext-1",
		"update":    map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "Analyze repo"}},
	})
	srv.notify("session/update", map[string]any{
		"sessionId": "ext-1",
		"update":    map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Checking files"}},
	})
	srv.notify("session/update", map[string]any{
		"sessionId": "ext-1",
		"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Here is the plan."}},
	})
	srv.notify("session/update", map[string]any{
		"sessionId": "ext-1",
		"update":    map[string]any{"sessionUpdate": "usage_update", "used": 85000, "size": 1048576},
	})
	srv.reply(loadReq, map[string]any{"sessionId": "ext-1", "models": map[string]any{"currentModelId": "gemini-4-neon-high"}})
	closeReq := srv.read()
	if closeReq["method"] != "session/close" {
		t.Fatalf("method = %v, want session/close", closeReq["method"])
	}
	srv.reply(closeReq, map[string]any{})

	select {
	case err := <-histErr:
		t.Fatal(err)
	case h := <-histCh:
		if len(h.Items) != 3 || h.Items[0].Kind != agent.ItemUser || h.Items[1].Kind != agent.ItemThinking || h.Items[2].Kind != agent.ItemAgent {
			t.Fatalf("history items = %+v", h.Items)
		}
		if h.Usage.ContextUsed != 85000 || h.Usage.ContextWindow != 1048576 || h.Model != "gemini-4-neon-high" {
			t.Fatalf("history meta = %+v", h)
		}
	}
}
