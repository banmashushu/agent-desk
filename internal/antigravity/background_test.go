package antigravity

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestInvokeSubagentEmitsBackgroundTasksAndTracksLiveTranscript(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	logURI := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(logPath), "/")}).String()

	var (
		mu     sync.Mutex
		events []agent.BackgroundTasks
	)
	s := newACPSession(nil, "parent-1", func(ev agent.Event) {
		if bg, ok := ev.(agent.BackgroundTasks); ok {
			mu.Lock()
			events = append(events, bg)
			mu.Unlock()
		}
	})
	s.pollInterval = 20 * time.Millisecond
	t.Cleanup(func() {
		s.mu.Lock()
		s.closed = true
		s.stopTaskPollerLocked()
		s.mu.Unlock()
	})

	// 1. Initial tool_call starts the subagent card immediately.
	startPayload, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "call-1",
		"name":          "invoke_subagent",
		"title":         "Run invoke_subagent",
		"status":        "in_progress",
		"rawInput": map[string]any{
			"Role":     "MCP & Native Module Researcher",
			"TypeName": "research",
			"Prompt":   "Audit MCP server and native Swift modules.",
		},
	})
	s.onUpdate(startPayload)

	mu.Lock()
	if len(events) != 1 || len(events[0].Tasks) != 1 {
		t.Fatalf("after tool_call, bg events = %+v", events)
	}
	got := events[0].Tasks[0]
	mu.Unlock()
	if got.ID != "call-1" || got.Description != "MCP & Native Module Researcher" || got.Kind != "research" || got.Status != "running" {
		t.Fatalf("initial task = %+v", got)
	}

	// 2. tool_call_update completes invoke_subagent with conversationId + logAbsoluteUri.
	donePayload, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call-1",
		"name":          "invoke_subagent",
		"title":         "Run invoke_subagent",
		"status":        "completed",
		"rawOutput": map[string]any{
			"output": "Created the following subagent:\n{\"conversationId\":\"sub-conv-1\",\"logAbsoluteUri\":\"" + logURI + "\"}",
		},
	})
	s.onUpdate(donePayload)

	mu.Lock()
	last := events[len(events)-1].Tasks[0]
	mu.Unlock()
	if last.ID != "sub-conv-1" || last.OutputFile != logPath || !last.Running() {
		t.Fatalf("after tool_call_update, task = %+v", last)
	}

	// 3. Subagent writes live tool calls to transcript.jsonl -> poller updates ToolUses & LastTool.
	inProgress := strings.Join([]string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","status":"DONE","content":"content=Audit MCP server"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4","input_tokens":1000,"output_tokens":200,"thinking":"Inspecting files","tool_calls":[{"name":"read_file","args":{"Path":"\"internal/mcpserver/server.go\""}},{"name":"run_command","args":{"toolSummary":"\"Search MCP\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":"package mcpserver"}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","content":"found 3 matches"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(inProgress), 0o600); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		cur := events[len(events)-1].Tasks[0]
		mu.Unlock()
		if cur.ToolUses == 2 && cur.LastTool == "run_command" && cur.Running() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("poller did not update ToolUses/LastTool, got %+v", cur)
		}
		time.Sleep(15 * time.Millisecond)
	}

	// 4. Subagent sends final report and completes -> poller marks completed with summary.
	finished := inProgress + strings.Join([]string{
		`{"step_index":4,"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4","tool_calls":[{"name":"send_message","args":{"Message":"\"## Audit Report\\nMCP supports ImageContent natively.\""}}]}`,
		`{"step_index":5,"type":"GENERIC","status":"DONE","content":"Message sent."}`,
		`{"step_index":6,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-03T03:31:44Z","content":"Audit complete."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(finished), 0o600); err != nil {
		t.Fatal(err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		cur := events[len(events)-1].Tasks[0]
		mu.Unlock()
		if cur.Status == "completed" && cur.Summary == "Audit Report" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("poller did not mark subagent completed, got %+v", cur)
		}
		time.Sleep(15 * time.Millisecond)
	}

	// 5. Driver.LoadBackgroundTask parses the transcript for the inspector modal.
	drv := NewDriver(nil)
	detail, err := drv.LoadBackgroundTask(context.Background(), "", "", agent.BackgroundTask{
		ID:         "sub-conv-1",
		OutputFile: logPath,
	})
	if err != nil {
		t.Fatalf("LoadBackgroundTask: %v", err)
	}
	if detail.Model != "gemini-4" || detail.Prompt != "Audit MCP server" || detail.Usage.Input != 1000 || detail.Usage.Output != 200 {
		t.Fatalf("detail metadata = %+v", detail)
	}
	if len(detail.Items) < 4 {
		t.Fatalf("expected thinking, tools, send_message report, and final reply; got %+v", detail.Items)
	}

	// 6. Starting a new user turn forgets ended tasks.
	s.mu.Lock()
	s.forgetEndedTasksLocked()
	evs := s.drainPendingEventsLocked()
	s.mu.Unlock()
	if len(evs) != 1 {
		t.Fatalf("expected BackgroundTasks clear event, got %+v", evs)
	}
	if bg := evs[0].(agent.BackgroundTasks); len(bg.Tasks) != 0 {
		t.Fatalf("expected 0 tasks after forgetEndedTasksLocked, got %+v", bg.Tasks)
	}
}

func TestManageSubagentsKillAndInterruptMarkTasksEnded(t *testing.T) {
	var last agent.BackgroundTasks
	s := newACPSession(nil, "parent-2", func(ev agent.Event) {
		if bg, ok := ev.(agent.BackgroundTasks); ok {
			last = bg
		}
	})

	start := func(callID, convID, role string) {
		p, _ := json.Marshal(map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    callID,
			"name":          "invoke_subagent",
			"status":        "completed",
			"rawInput":      map[string]any{"Role": role, "TypeName": "research"},
			"rawOutput":     map[string]any{"conversationId": convID},
		})
		s.onUpdate(p)
	}
	start("c1", "sub-1", "Worker A")
	start("c2", "sub-2", "Worker B")
	if len(last.Tasks) != 2 || !last.Tasks[0].Running() || !last.Tasks[1].Running() {
		t.Fatalf("tasks = %+v", last.Tasks)
	}

	// manage_subagents kill sub-1 marks only sub-1 killed.
	kill, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "c-kill",
		"name":          "manage_subagents",
		"status":        "completed",
		"rawInput":      map[string]any{"Action": "kill", "ConversationIds": []string{"sub-1"}},
	})
	s.onUpdate(kill)
	if last.Tasks[0].Status != "killed" || !last.Tasks[1].Running() {
		t.Fatalf("after kill sub-1, tasks = %+v", last.Tasks)
	}

	// Interrupting the parent turn marks remaining running subagent cancelled.
	s.finishTurnTasks(agent.StatusInterrupted)
	if last.Tasks[1].Status != "cancelled" {
		t.Fatalf("after interrupt, sub-2 status = %q, want cancelled", last.Tasks[1].Status)
	}
}

// A completion update that carries only the toolCallId, status and result
// still belongs to the invoke_subagent call it continues: the subagent keeps
// running (its transcript is watched) instead of being closed with the turn.
func TestSparseInvokeSubagentUpdateMergesByToolCallID(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	logURI := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(logPath), "/")}).String()
	var last agent.BackgroundTasks
	s := newACPSession(nil, "parent-3", func(ev agent.Event) {
		if bg, ok := ev.(agent.BackgroundTasks); ok {
			last = bg
		}
	})
	s.pollInterval = time.Hour // the transcript is not written in this test
	t.Cleanup(func() {
		s.mu.Lock()
		s.closed = true
		s.stopTaskPollerLocked()
		s.mu.Unlock()
	})

	start, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "call-sparse",
		"name":          "invoke_subagent",
		"status":        "in_progress",
		"rawInput":      map[string]any{"Role": "Sparse Worker", "TypeName": "research"},
	})
	s.onUpdate(start)
	done, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "call-sparse",
		"status":        "completed",
		"rawOutput":     map[string]any{"conversationId": "sub-sparse", "logAbsoluteUri": logURI},
	})
	s.onUpdate(done)

	if len(last.Tasks) != 1 {
		t.Fatalf("tasks = %+v", last.Tasks)
	}
	got := last.Tasks[0]
	if got.ID != "sub-sparse" || got.OutputFile != logPath || got.Description != "Sparse Worker" || !got.Running() {
		t.Fatalf("after sparse completion, task = %+v", got)
	}

	s.finishTurnTasks(agent.StatusDone)
	if !last.Tasks[0].Running() {
		t.Fatalf("parent turn end closed a subagent still working: %+v", last.Tasks[0])
	}
}

// A sparse manage_subagents completion takes its action from the call's
// earlier update with the same toolCallId.
func TestSparseManageSubagentsUpdateMergesInput(t *testing.T) {
	var last agent.BackgroundTasks
	s := newACPSession(nil, "parent-4", func(ev agent.Event) {
		if bg, ok := ev.(agent.BackgroundTasks); ok {
			last = bg
		}
	})
	launch, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "c1",
		"name":          "invoke_subagent",
		"status":        "completed",
		"rawInput":      map[string]any{"Role": "Worker"},
		"rawOutput":     map[string]any{"conversationId": "sub-1"},
	})
	s.onUpdate(launch)
	pending, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "c-kill",
		"name":          "manage_subagents",
		"status":        "in_progress",
		"rawInput":      map[string]any{"Action": "kill", "ConversationIds": []string{"sub-1"}},
	})
	s.onUpdate(pending)
	if !last.Tasks[0].Running() {
		t.Fatalf("kill applied before it completed: %+v", last.Tasks[0])
	}
	finished, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "c-kill",
		"status":        "completed",
	})
	s.onUpdate(finished)
	if last.Tasks[0].Status != "killed" {
		t.Fatalf("sparse manage_subagents completion ignored: %+v", last.Tasks[0])
	}
}
