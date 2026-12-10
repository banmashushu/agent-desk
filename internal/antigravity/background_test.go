package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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

func TestInvokeSubagentResolvesFromParentTranscriptWhenACPOmitsRawOutput(t *testing.T) {
	brainDir := t.TempDir()
	parentID := "parent-live-1"
	sub1ID := "sub-archery-1111"
	sub2ID := "sub-jsondiff-2222"

	mkLog := func(id string) (string, string) {
		p := filepath.Join(brainDir, id, ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		uri := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(p), "/")}).String()
		return p, uri
	}
	parentLog, _ := mkLog(parentID)
	sub1Log, sub1URI := mkLog(sub1ID)
	sub2Log, sub2URI := mkLog(sub2ID)

	longPrompt1 := "Implement Archery MRU pinning and left tree schema cache reuse in /repo/local-env-dashboard with full unit tests and clean Chinese comments."
	truncatedPrompt1 := longPrompt1[:64] + "\n<truncated 1200 bytes>\ntail"
	longPrompt2 := "Implement JSON Diff tab with semantic comparison and path filtering in /repo/local-env-dashboard with full unit tests."

	// Parent transcript mirrors real `agy` output: update_steps + 2 invoke_subagent calls,
	// followed by OK + 2 "Created the following subagent" GENERIC records.
	now := time.Now().UTC().Format(time.RFC3339)
	parentLines := []string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + now + `","tool_calls":[` +
			`{"name":"update_steps","args":{"steps":"[]"}},` +
			`{"name":"invoke_subagent","args":{"Prompt":` + mustJSONString(truncatedPrompt1) + `,"Role":"\"Archery UX Engineer\"","TypeName":"\"self\""}},` +
			`{"name":"invoke_subagent","args":{"Prompt":` + mustJSONString(longPrompt2) + `,"Role":"\"JSON Diff Engineer\"","TypeName":"\"self\""}}` +
			`]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"` + now + `","content":"OK"}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","created_at":"` + now + `","content":"Created the following subagent:\n{\n  \"conversationId\":  \"` + sub1ID + `\",\n  \"logAbsoluteUri\":  \"` + sub1URI + `\"\n}"}`,
		`{"step_index":4,"type":"GENERIC","status":"DONE","created_at":"` + now + `","content":"Created the following subagent:\n{\n  \"conversationId\":  \"` + sub2ID + `\",\n  \"logAbsoluteUri\":  \"` + sub2URI + `\"\n}"}`,
	}
	if err := os.WriteFile(parentLog, []byte(strings.Join(parentLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Subagent 1 has already finished; Subagent 2 is actively running tool calls.
	sub1Lines := []string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","status":"DONE","content":"content=` + longPrompt1 + `"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon-high","input_tokens":500,"output_tokens":100,"tool_calls":[{"name":"read_file","args":{"Path":"\"archerymru.go\""}},{"name":"send_message","args":{"Message":"\"Archery MRU & schema sync finished.\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":"package queryview"}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","content":"Message sent."}`,
		`{"step_index":4,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + now + `","content":"Done."}`,
	}
	if err := os.WriteFile(sub1Log, []byte(strings.Join(sub1Lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub2InProgress := strings.Join([]string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","status":"DONE","content":"content=` + longPrompt2 + `"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon-high","tool_calls":[{"name":"read_file","args":{"Path":"\"diff.go\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":"package jsonview"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(sub2Log, []byte(sub2InProgress), 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		mu   sync.Mutex
		last agent.BackgroundTasks
	)
	s := newACPSession(nil, parentID, func(ev agent.Event) {
		if bg, ok := ev.(agent.BackgroundTasks); ok {
			mu.Lock()
			last = bg
			mu.Unlock()
		}
	})
	s.brainDir = brainDir
	s.pollInterval = 20 * time.Millisecond
	t.Cleanup(func() {
		s.mu.Lock()
		s.closed = true
		s.stopTaskPollerLocked()
		s.mu.Unlock()
	})

	// Emit real `agy acp` frames: status="completed", NO rawOutput at all!
	for _, tc := range []struct {
		id, role, prompt string
	}{
		{"call_111", "Archery UX Engineer", longPrompt1},
		{"call_222", "JSON Diff Engineer", longPrompt2},
	} {
		payload, _ := json.Marshal(map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    tc.id,
			"name":          "invoke_subagent",
			"title":         "Run invoke_subagent",
			"status":        "completed",
			"args":          map[string]any{"Role": tc.role, "TypeName": "self", "Prompt": tc.prompt},
			"rawInput":      map[string]any{"Role": tc.role, "TypeName": "self", "Prompt": tc.prompt},
		})
		s.onUpdate(payload)
	}

	// Wait until poller resolves both from parent transcript, marks sub1 completed, and tracks sub2 running.
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		tasks := append([]agent.BackgroundTask(nil), last.Tasks...)
		mu.Unlock()
		if len(tasks) == 2 &&
			tasks[0].ID == sub1ID && tasks[0].Status == "completed" && tasks[0].ToolUses == 2 &&
			tasks[1].ID == sub2ID && tasks[1].Running() && tasks[1].ToolUses == 1 && tasks[1].LastTool == "read_file" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("parent transcript resolution did not converge, got %+v", tasks)
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Now finish subagent 2 and verify it transitions to completed as well.
	sub2Done := sub2InProgress + `{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + now + `","content":"JSON Diff finished."}` + "\n"
	if err := os.WriteFile(sub2Log, []byte(sub2Done), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		tasks := append([]agent.BackgroundTask(nil), last.Tasks...)
		mu.Unlock()
		if len(tasks) == 2 && tasks[1].Status == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("subagent 2 did not transition to completed, got %+v", tasks)
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Verify Driver.LoadBackgroundTask also resolves via parent providerID fallback even with old toolCallId & empty OutputFile.
	drv := &Driver{brainDir: brainDir}
	det, err := drv.LoadBackgroundTask(context.Background(), "", parentID, agent.BackgroundTask{
		ID:          "call_111",
		Description: "Archery UX Engineer",
		Kind:        "self",
		Prompt:      longPrompt1,
	})
	if err != nil {
		t.Fatalf("LoadBackgroundTask fallback: %v", err)
	}
	if det.Path != sub1Log || det.Model != "gemini-4-neon-high" || len(det.Items) == 0 {
		t.Fatalf("unexpected fallback detail: %+v", det)
	}
}

func mustJSONString(s string) string {
	// Double-encode like Antigravity's transcript.jsonl tool_calls args map (JSON string inside JSON string).
	inner, _ := json.Marshal(s)
	outer, _ := json.Marshal(string(inner))
	return string(outer)
}

func TestPollerShutdownRaceDoesNotStrandNewSubagent(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339)

	for iter := 0; iter < 15; iter++ {
		log1 := filepath.Join(dir, fmt.Sprintf("sub1-%d.jsonl", iter))
		log2 := filepath.Join(dir, fmt.Sprintf("sub2-%d.jsonl", iter))
		doneLine := `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + now + `","content":"Finished."}` + "\n"
		if err := os.WriteFile(log1, []byte(doneLine), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(log2, []byte(doneLine), 0o600); err != nil {
			t.Fatal(err)
		}

		var (
			mu   sync.Mutex
			last agent.BackgroundTasks
		)
		s := newACPSession(nil, fmt.Sprintf("parent-race-%d", iter), func(ev agent.Event) {
			if bg, ok := ev.(agent.BackgroundTasks); ok {
				mu.Lock()
				last = bg
				mu.Unlock()
			}
		})
		s.pollInterval = 5 * time.Millisecond

		launch := func(callID, convID, logPath string) {
			logURI := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(logPath), "/")}).String()
			p, _ := json.Marshal(map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    callID,
				"name":          "invoke_subagent",
				"status":        "completed",
				"rawInput":      map[string]any{"Role": convID, "TypeName": "research"},
				"rawOutput":     map[string]any{"conversationId": convID, "logAbsoluteUri": logURI},
			})
			s.onUpdate(p)
		}

		// Launch sub1 (immediately completable so poller enters shutdown path)
		// and concurrently launch sub2 right on top of it.
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			launch("c1", "sub-1", log1)
		}()
		go func() {
			defer wg.Done()
			launch("c2", "sub-2", log2)
		}()
		wg.Wait()

		deadline := time.Now().Add(2 * time.Second)
		for {
			mu.Lock()
			tasks := append([]agent.BackgroundTask(nil), last.Tasks...)
			mu.Unlock()
			completed := 0
			for _, tk := range tasks {
				if tk.Status == "completed" {
					completed++
				}
			}
			if len(tasks) == 2 && completed == 2 {
				break
			}
			if time.Now().After(deadline) {
				s.mu.Lock()
				s.closed = true
				s.stopTaskPollerLocked()
				s.mu.Unlock()
				t.Fatalf("iter %d: poller stranded a subagent; tasks = %+v", iter, tasks)
			}
			time.Sleep(5 * time.Millisecond)
		}

		s.mu.Lock()
		s.closed = true
		s.stopTaskPollerLocked()
		s.mu.Unlock()
	}
}

func TestOversizedTranscriptLineSkippedCleanly(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339)
	hugeContent := strings.Repeat("x", maxTranscriptLineLen+2048)

	// 1. Parent transcript with >4 MiB GENERIC line before a valid subagent launch.
	parentLog := filepath.Join(dir, "parent.jsonl")
	subLog := filepath.Join(dir, "sub.jsonl")
	subURI := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(subLog), "/")}).String()
	parentContent := strings.Join([]string{
		`{"step_index":0,"type":"GENERIC","status":"DONE","content":"` + hugeContent + `"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + now + `","tool_calls":[{"name":"invoke_subagent","args":{"Role":"\"Oversize Worker\"","TypeName":"\"research\"","Prompt":"\"Check huge lines\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"` + now + `","content":"Created the following subagent:\n{\"conversationId\":\"sub-big-1\",\"logAbsoluteUri\":\"` + subURI + `\"}"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(parentLog, []byte(parentContent), 0o600); err != nil {
		t.Fatal(err)
	}
	launches := parseParentSubagentLaunches(parentLog, dir)
	if len(launches) != 1 || launches[0].convID != "sub-big-1" || launches[0].logPath != subLog {
		t.Fatalf("parseParentSubagentLaunches after >4 MiB line = %+v", launches)
	}

	// 2. Subagent transcript with >4 MiB line before final DONE PLANNER_RESPONSE.
	subContent := strings.Join([]string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","status":"DONE","content":"content=Check huge lines"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4","tool_calls":[{"name":"read_file","args":{"Path":"\"big.bin\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":"` + hugeContent + `"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + now + `","content":"Survived oversized line."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(subLog, []byte(subContent), 0o600); err != nil {
		t.Fatal(err)
	}

	st, ok := probeSubagentTranscript(subLog)
	if !ok || st.status != "completed" || st.toolUses != 1 || st.summary != "Survived oversized line." {
		t.Fatalf("probeSubagentTranscript after >4 MiB line = %+v (ok=%v)", st, ok)
	}

	detail := loadAntigravitySubagentTranscript(subLog)
	if detail.Prompt != "Check huge lines" || detail.Model != "gemini-4" || len(detail.Items) != 2 {
		t.Fatalf("loadAntigravitySubagentTranscript after >4 MiB line = %+v", detail)
	}
	if detail.Items[1].Kind != agent.ItemAgent || detail.Items[1].Text != "Survived oversized line." {
		t.Fatalf("final item after >4 MiB line = %+v", detail.Items[1])
	}
}

func TestTranscriptStatCacheSkipsUnchangedFilesAndReloadsOnChange(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "sub.jsonl")
	now := time.Now().UTC().Format(time.RFC3339)
	initial := `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"Working step 1","tool_calls":[{"name":"read_file","args":{"Path":"\"a.go\""}}]}` + "\n"
	if err := os.WriteFile(logPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newACPSession(nil, "parent-cache", nil)
	s.subagents["sub-1"] = subagentTask{
		seq: 1,
		info: agent.BackgroundTask{
			ID:         "sub-1",
			Status:     "running",
			OutputFile: logPath,
		},
	}

	if !s.syncSubagentTranscripts() {
		t.Fatal("expected subagent still running after first sync")
	}
	s.mu.Lock()
	cached, ok := s.subagentCache[logPath]
	if !ok || cached.state.summary != "Working step 1" {
		s.mu.Unlock()
		t.Fatalf("unexpected cached entry after first sync: ok=%v entry=%+v", ok, cached)
	}
	// Put a sentinel in the cache entry; if the file is unchanged on disk, the
	// next sync must reuse the cached entry rather than re-reading the file.
	cached.state.summary = "from-stat-cache"
	s.subagentCache[logPath] = cached
	s.mu.Unlock()

	if !s.syncSubagentTranscripts() {
		t.Fatal("expected subagent still running after cached sync")
	}
	s.mu.Lock()
	gotSummary := s.subagents["sub-1"].info.Summary
	s.mu.Unlock()
	if gotSummary != "from-stat-cache" {
		t.Fatalf("summary = %q, want %q (stat cache was bypassed)", gotSummary, "from-stat-cache")
	}

	// Appending a completion line changes file size -> cache invalidates and reloads.
	updated := initial + `{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + now + `","content":"All done now."}` + "\n"
	if err := os.WriteFile(logPath, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	if s.syncSubagentTranscripts() {
		t.Fatal("expected subagent completed after file update")
	}
	s.mu.Lock()
	gotTask := s.subagents["sub-1"].info
	s.mu.Unlock()
	if gotTask.Status != "completed" || gotTask.Summary != "All done now." {
		t.Fatalf("after file update, task = %+v", gotTask)
	}
}

func TestLoadSubagentTranscriptTruncatesUTF8OnRuneBoundary(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "utf8.jsonl")
	// 6000 × 3-byte Chinese runes = 18000 bytes; 16<<10 = 16384 is 1 byte into a 3-byte rune.
	cjk := strings.Repeat("中", 6000)
	// 5000 × 4-byte emoji runes = 20000 bytes; prefix with 1 ASCII byte so 16384 falls mid-emoji.
	emoji := "a" + strings.Repeat("🚀", 5000)

	lines := []string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"toolSummary":"\"CJK\""}},{"name":"run_command","args":{"toolSummary":"\"Emoji\""}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":` + string(mustMarshal(t, cjk)) + `}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","content":` + string(mustMarshal(t, emoji)) + `}`,
	}
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	detail := loadAntigravitySubagentTranscript(logPath)
	if len(detail.Items) != 2 {
		t.Fatalf("expected 2 tool items, got %d", len(detail.Items))
	}
	for i, it := range detail.Items {
		if !utf8.ValidString(it.Text) {
			t.Fatalf("item %d has invalid UTF-8 after truncation", i)
		}
		if !strings.HasSuffix(it.Text, "\n…") {
			t.Fatalf("item %d missing truncation suffix", i)
		}
		body := strings.TrimSuffix(it.Text, "\n…")
		if len(body) > 16<<10 {
			t.Fatalf("item %d truncated body len = %d > %d", i, len(body), 16<<10)
		}
	}
}

func TestProbeSubagentTranscriptUpdatesSummaryToLatestResponse(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339)

	// Case 1: Multiple PLANNER_RESPONSE records without send_message must update
	// summary to the final response rather than latching onto the first one.
	p1 := filepath.Join(dir, "planner.jsonl")
	lines1 := []string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"Let me inspect the repository first.","tool_calls":[{"name":"read_file","args":{"Path":"\"a.go\""}}]}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","content":"Now running the test suite.","tool_calls":[{"name":"run_command","args":{"toolSummary":"\"Run tests\""}}]}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + now + `","content":"Fixed all 3 issues and verified tests pass."}`,
	}
	if err := os.WriteFile(p1, []byte(strings.Join(lines1, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st1, ok := probeSubagentTranscript(p1)
	if !ok || st1.status != "completed" || st1.summary != "Fixed all 3 issues and verified tests pass." {
		t.Fatalf("case 1 state = %+v (ok=%v)", st1, ok)
	}

	// Case 2: Multiple send_message calls update summary to the latest send_message,
	// and a brief trailing closing content does not clobber the report.
	p2 := filepath.Join(dir, "sendmsg.jsonl")
	lines2 := []string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"Starting audit.","tool_calls":[{"name":"send_message","args":{"Message":"\"Intermediate progress update\""}}]}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"send_message","args":{"Message":"\"## Final Summary\\nEverything verified.\""}}]}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"` + now + `","content":"Done."}`,
	}
	if err := os.WriteFile(p2, []byte(strings.Join(lines2, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st2, ok := probeSubagentTranscript(p2)
	if !ok || st2.status != "completed" || st2.summary != "Final Summary" {
		t.Fatalf("case 2 state = %+v (ok=%v)", st2, ok)
	}
}

func TestJSONNullFallbackInToolCallAndMerge(t *testing.T) {
	var last agent.BackgroundTasks
	s := newACPSession(nil, "parent-null", func(ev agent.Event) {
		if bg, ok := ev.(agent.BackgroundTasks); ok {
			last = bg
		}
	})

	// 1. Initial tool_call has rawInput: null, args has actual input.
	startPayload := []byte(`{
		"sessionUpdate": "tool_call",
		"toolCallId": "call-null-1",
		"name": "invoke_subagent",
		"title": "Run invoke_subagent",
		"status": "in_progress",
		"rawInput": null,
		"args": {"Role": "Null Fallback Worker", "TypeName": "research", "Prompt": "Check null handling"}
	}`)
	s.onUpdate(startPayload)

	if len(last.Tasks) != 1 {
		t.Fatalf("expected 1 task after start, got %+v", last.Tasks)
	}
	if got := last.Tasks[0]; got.Description != "Null Fallback Worker" || got.Kind != "research" || got.Prompt != "Check null handling" {
		t.Fatalf("rawInput:null did not fall back to args: %+v", got)
	}

	// 2. Sparse update has rawInput: null and rawOutput: null, with output in content.
	donePayload := []byte(`{
		"sessionUpdate": "tool_call_update",
		"toolCallId": "call-null-1",
		"status": "completed",
		"rawInput": null,
		"rawOutput": null,
		"content": [{"type":"content","content":{"type":"text","text":"Created the following subagent:\n{\"conversationId\":\"sub-null-1\"}"}}]
	}`)
	s.onUpdate(donePayload)

	if len(last.Tasks) != 1 {
		t.Fatalf("expected 1 task after update, got %+v", last.Tasks)
	}
	if got := last.Tasks[0]; got.ID != "sub-null-1" || got.Description != "Null Fallback Worker" || got.Kind != "research" || !got.Running() {
		t.Fatalf("sparse null update failed to merge cached input or fallback to content: %+v", got)
	}
}

func TestPathHardeningAndFileURIToPath(t *testing.T) {
	for _, bad := range []string{"", " ", ".", "..", "a/b", `a\b`, "bad\x00id"} {
		if got := antigravityTranscriptPath("/brain", bad); got != "" {
			t.Errorf("antigravityTranscriptPath(%q) = %q, want empty", bad, got)
		}
	}
	if got := antigravityTranscriptPath("/brain", "sub-123"); got == "" {
		t.Error("antigravityTranscriptPath rejected valid convID")
	}

	cases := []struct {
		in   string
		want string
	}{
		{"file:///tmp/my%20dir/transcript.jsonl", filepath.FromSlash("/tmp/my dir/transcript.jsonl")},
		{"file://localhost/tmp/transcript.jsonl", filepath.FromSlash("/tmp/transcript.jsonl")},
		{"file:///C:/Users/alice/transcript.jsonl", filepath.FromSlash("C:/Users/alice/transcript.jsonl")},
		{"file://C:/Users/alice/transcript.jsonl", filepath.FromSlash("C:/Users/alice/transcript.jsonl")},
		{"file://fileserver/share/logs/transcript.jsonl", filepath.FromSlash("//fileserver/share/logs/transcript.jsonl")},
	}
	for _, tc := range cases {
		if got := fileURIToPath(tc.in); got != tc.want {
			t.Errorf("fileURIToPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// JSON-escaped logAbsoluteUri inside embedded text should unescape cleanly.
	raw := json.RawMessage(`{"output":"Created:\n{\"conversationId\":\"sub-esc\",\"logAbsoluteUri\":\"file:\\/\\/\\/tmp\\/my\\u0020dir\\/transcript.jsonl\"}"}`)
	convID, logPath := parseSubagentOutput(raw)
	if convID != "sub-esc" || logPath != filepath.FromSlash("/tmp/my dir/transcript.jsonl") {
		t.Fatalf("parseSubagentOutput escaped URI = (%q, %q)", convID, logPath)
	}
}

func TestFinishTurnTasksForTurnIsolatesConcurrentTurnSubagents(t *testing.T) {
	var last agent.BackgroundTasks
	s := newACPSession(nil, "parent-turn", func(ev agent.Event) {
		if bg, ok := ev.(agent.BackgroundTasks); ok {
			last = bg
		}
	})

	s.mu.Lock()
	s.turnID = "turn-1"
	s.mu.Unlock()
	p1, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "c-t1",
		"name":          "invoke_subagent",
		"status":        "completed",
		"rawInput":      map[string]any{"Role": "Turn 1 Worker"},
	})
	s.onUpdate(p1)

	s.mu.Lock()
	s.turnID = "turn-2"
	s.mu.Unlock()
	p2, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "c-t2",
		"name":          "invoke_subagent",
		"status":        "completed",
		"rawInput":      map[string]any{"Role": "Turn 2 Worker"},
	})
	s.onUpdate(p2)

	// Finishing turn-1 must close turn-1's unobservable task without touching turn-2's task.
	s.finishTurnTasksForTurn("turn-1", agent.StatusDone)
	if len(last.Tasks) != 2 {
		t.Fatalf("tasks = %+v", last.Tasks)
	}
	if last.Tasks[0].Status != "completed" || !last.Tasks[1].Running() {
		t.Fatalf("turn-1 finish affected turn-2 task: %+v", last.Tasks)
	}

	// Interrupting turn-1 must also leave turn-2's running task untouched.
	s.finishTurnTasksForTurn("turn-1", agent.StatusInterrupted)
	if !last.Tasks[1].Running() {
		t.Fatalf("turn-1 interrupt cancelled turn-2 task: %+v", last.Tasks)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
