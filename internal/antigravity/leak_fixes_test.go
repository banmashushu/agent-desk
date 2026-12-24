package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"agent-desk/internal/agent"
)

func TestClipToolTextExtractDiffAndHistory(t *testing.T) {
	// 1. clipToolText respects UTF-8 rune boundaries at 64 KiB.
	hugeCJK := strings.Repeat("汉", 30_000) // 90_000 bytes > 64 KiB
	clipped := clipToolText(hugeCJK)
	if !utf8.ValidString(clipped) {
		t.Fatal("clipToolText produced invalid UTF-8")
	}
	if !strings.HasSuffix(clipped, "\n…") {
		t.Fatal("clipToolText missing truncation suffix")
	}
	if body := strings.TrimSuffix(clipped, "\n…"); len(body) > maxToolText {
		t.Fatalf("clipped body len = %d, want <= %d", len(body), maxToolText)
	}

	// 2. extractToolOutputs clips multi-MB output.
	hugeOut, _ := json.Marshal(map[string]any{"output": strings.Repeat("A", 2<<20)})
	gotOut := extractToolOutputs(hugeOut, nil)
	if len(gotOut) > maxToolText+len("\n…") {
		t.Fatalf("extractToolOutputs len = %d, want <= %d", len(gotOut), maxToolText+len("\n…"))
	}
	if !strings.HasSuffix(gotOut, "\n…") {
		t.Fatal("extractToolOutputs missing truncation suffix")
	}

	// 3. formatACPDiff clips huge diffs cleanly on UTF-8 boundary.
	oldText := strings.Repeat("旧行内容\n", 15_000)
	newText := strings.Repeat("新行内容\n", 15_000)
	diff := formatACPDiff("big.go", oldText, newText)
	if !utf8.ValidString(diff) {
		t.Fatal("formatACPDiff produced invalid UTF-8")
	}
	if len(diff) > maxToolText+len("\n…") {
		t.Fatalf("formatACPDiff len = %d, want <= %d", len(diff), maxToolText+len("\n…"))
	}
	if !strings.HasSuffix(diff, "\n…") {
		t.Fatal("formatACPDiff missing truncation suffix")
	}

	// 4. historyCollector.recordTool clips large tool outputs.
	col := newHistoryCollector()
	rawTool, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tc-big",
		"name":          "run_command",
		"status":        "completed",
		"rawOutput":     map[string]any{"output": strings.Repeat("Z", 1<<20)},
	})
	col.onUpdate(rawTool)
	items, _, _, _ := col.finish()
	if len(items) != 1 {
		t.Fatalf("history items = %d, want 1", len(items))
	}
	if len(items[0].Text) > maxToolText+len("\n…") {
		t.Fatalf("history tool output len = %d, want <= %d", len(items[0].Text), maxToolText+len("\n…"))
	}
}

func TestEndTurnClearsToolsAndSubagentCalls(t *testing.T) {
	c, srv := newMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	events := make(chan agent.Event, 32)
	s := newACPSession(c, "sess-clear", func(ev agent.Event) { events <- ev })
	c.register(s)
	defer s.Close()

	// Normal turn completion clears s.tools and s.subagentCalls immediately.
	if err := s.Send(ctx, "do work"); err != nil {
		t.Fatal(err)
	}
	req := srv.read()
	if req["method"] != "session/prompt" {
		t.Fatalf("method = %v", req["method"])
	}
	// Send in-progress tool_call and invoke_subagent that never send a completed update.
	s.onUpdate(mustMarshal(t, map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "tool-orphan",
		"name":          "run_command",
		"status":        "in_progress",
	}))
	s.onUpdate(mustMarshal(t, map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "sub-orphan",
		"name":          "invoke_subagent",
		"status":        "in_progress",
		"rawInput":      map[string]any{"Role": "Orphan Worker", "TypeName": "research"},
	}))
	s.mu.Lock()
	if len(s.tools) != 2 || len(s.subagentCalls) != 1 {
		s.mu.Unlock()
		t.Fatalf("before endTurn: tools=%d subagentCalls=%d", len(s.tools), len(s.subagentCalls))
	}
	s.mu.Unlock()

	srv.reply(req, map[string]any{"stopReason": "end_turn"})

	waitEnded := func() agent.Status {
		for {
			select {
			case ev := <-events:
				if te, ok := ev.(agent.TurnEnded); ok {
					return te.Status
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for TurnEnded")
			}
		}
	}
	if st := waitEnded(); st != agent.StatusDone {
		t.Fatalf("status = %v, want StatusDone", st)
	}

	s.mu.Lock()
	toolsLen := len(s.tools)
	subCallsLen := len(s.subagentCalls)
	s.mu.Unlock()
	if toolsLen != 0 || subCallsLen != 0 {
		t.Fatalf("after endTurn: tools=%d subagentCalls=%d, want 0/0", toolsLen, subCallsLen)
	}

	// Cancelled/interrupted turn also clears s.tools and s.subagentCalls.
	if err := s.Send(ctx, "cancel me"); err != nil {
		t.Fatal(err)
	}
	req = srv.read()
	s.onUpdate(mustMarshal(t, map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "sub-cancel",
		"name":          "invoke_subagent",
		"status":        "in_progress",
		"rawInput":      map[string]any{"Role": "Cancel Worker"},
	}))
	srv.reply(req, map[string]any{"stopReason": "cancelled"})
	if st := waitEnded(); st != agent.StatusInterrupted {
		t.Fatalf("status = %v, want StatusInterrupted", st)
	}
	s.mu.Lock()
	toolsLen = len(s.tools)
	subCallsLen = len(s.subagentCalls)
	s.mu.Unlock()
	if toolsLen != 0 || subCallsLen != 0 {
		t.Fatalf("after cancelled endTurn: tools=%d subagentCalls=%d, want 0/0", toolsLen, subCallsLen)
	}
}

func TestSubagentPollerStopsOnStaleTranscriptAndClearsParentCache(t *testing.T) {
	dir := t.TempDir()
	missingPath := filepath.Join(dir, "missing.jsonl")
	stalePath := filepath.Join(dir, "stale.jsonl")
	if err := os.WriteFile(stalePath, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"Working","tool_calls":[{"name":"read_file","args":{}}]}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var clkMu sync.Mutex
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clkMu.Lock()
		defer clkMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clkMu.Lock()
		now = now.Add(d)
		clkMu.Unlock()
	}

	s := newACPSession(nil, "parent-stale", nil)
	s.pollInterval = 10 * time.Millisecond
	s.pollStaleTimeout = 10 * time.Minute
	s.now = getNow
	s.parentCache = parentTranscriptCache{
		path:     filepath.Join(dir, "parent.jsonl"),
		launches: []parentSubagentLaunch{{convID: "old", prompt: "cached"}},
	}
	t.Cleanup(func() {
		s.mu.Lock()
		s.closed = true
		s.stopTaskPollerLocked()
		s.mu.Unlock()
	})

	// Start with two running subagents: one missing file, one existing unchanged file.
	// While parent turnActive == true, poller must NOT stop even past 10 minutes.
	s.mu.Lock()
	s.turnActive = true
	s.subagents["sub-missing"] = subagentTask{
		seq:          1,
		lastActivity: getNow(),
		info:         agent.BackgroundTask{ID: "sub-missing", Status: "running", OutputFile: missingPath, Started: getNow()},
	}
	s.subagents["sub-stale"] = subagentTask{
		seq:          2,
		lastActivity: getNow(),
		info:         agent.BackgroundTask{ID: "sub-stale", Status: "running", OutputFile: stalePath, Started: getNow()},
	}
	s.mu.Unlock()

	s.ensureTaskPoller()

	// Wait for first probe to populate subagentCache for stalePath.
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		_, cached := s.subagentCache[stalePath]
		s.mu.Unlock()
		if cached {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for initial subagent probe")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Advance clock by 15 minutes while parent is STILL busy: poller must stay alive.
	advance(15 * time.Minute)
	time.Sleep(40 * time.Millisecond)
	s.mu.Lock()
	runningWhileBusy := s.pollRunning
	s.mu.Unlock()
	if !runningWhileBusy {
		t.Fatal("poller stopped while parent session was still busy")
	}

	// Once parent becomes idle, poller should detect both subagents as stale, stop,
	// and clear s.parentCache.
	s.mu.Lock()
	s.turnActive = false
	s.mu.Unlock()

	deadline = time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		running := s.pollRunning
		cachePath := s.parentCache.path
		cacheLaunches := len(s.parentCache.launches)
		s.mu.Unlock()
		if !running {
			if cachePath != "" || cacheLaunches != 0 {
				t.Fatalf("parentCache not cleared on poller stop: path=%q launches=%d", cachePath, cacheLaunches)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("poller did not stop for stale subagents when parent became idle")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLoadAntigravitySubagentTranscriptClonesReslicedItems(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "many.jsonl")
	var b strings.Builder
	for i := 0; i < maxSubagentItems+25; i++ {
		fmt.Fprintf(&b, `{"step_index":%d,"type":"PLANNER_RESPONSE","status":"DONE","content":"msg-%d"}`+"\n", i, i)
	}
	if err := os.WriteFile(logPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	detail := loadAntigravitySubagentTranscript(logPath)
	if len(detail.Items) != maxSubagentItems {
		t.Fatalf("len(Items) = %d, want %d", len(detail.Items), maxSubagentItems)
	}
	if cap(detail.Items) != maxSubagentItems {
		t.Fatalf("cap(Items) = %d, want %d (slice should be cloned to release old backing array)", cap(detail.Items), maxSubagentItems)
	}
}
