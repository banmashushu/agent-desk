package claude

import (
	"encoding/json"
	"testing"

	"agent-desk/internal/agent"
)

// TestAResumedRunIgnoresTheEarlierRunsEnd keeps a task that runs again
// under its id running when the end of its earlier run is told late.
func TestAResumedRunIgnoresTheEarlierRunsEnd(t *testing.T) {
	s, _, _, _ := openPeerSession(t)
	s.onLiveTasks(json.RawMessage(`{"tasks":[{"task_id":"a","run_id":"000000001-a1b2c3d4","task_type":"local_agent","description":"one"}]}`))
	s.onTask("task_started", json.RawMessage(`{"task_id":"a","run_id":"000000001-a1b2c3d4","description":"one","is_backgrounded":true}`))
	s.onLiveTasks(json.RawMessage(`{"tasks":[]}`))
	s.onLiveTasks(json.RawMessage(`{"tasks":[{"task_id":"a","run_id":"000000002-a1b2c3d4","task_type":"local_agent","description":"two"}]}`))
	s.onTask("task_started", json.RawMessage(`{"task_id":"a","run_id":"000000002-a1b2c3d4","description":"two","is_backgrounded":true}`))
	s.onTask("task_notification", json.RawMessage(`{"task_id":"a","run_id":"000000001-a1b2c3d4","status":"completed","summary":"one finished"}`))
	s.onLiveTasks(json.RawMessage(`{"tasks":[{"task_id":"a","run_id":"000000002-a1b2c3d4","task_type":"local_agent","description":"two"}]}`))
	if n := (agent.Snapshot{Background: s.background}).BackgroundRunning(); n != 1 {
		t.Fatalf("resumed live run has %d running, tasks = %+v", n, s.background)
	}
	if got := s.background[0].Summary; got != "" {
		t.Fatalf("resumed run took the earlier run's summary %q", got)
	}
}

// TestTheLiveSetUpdatesDescriptions takes a task's description as the live
// set says it now.
func TestTheLiveSetUpdatesDescriptions(t *testing.T) {
	s, _, _, _ := openPeerSession(t)
	s.onLiveTasks(json.RawMessage(`{"tasks":[{"task_id":"a","task_type":"mcp_task","description":"first"}]}`))
	s.onLiveTasks(json.RawMessage(`{"tasks":[{"task_id":"a","task_type":"mcp_task","description":"updated"}]}`))
	if got := s.background[0].Description; got != "updated" {
		t.Fatalf("description = %q, want %q", got, "updated")
	}
}

// TestATasksEndCountsItsLastToolCalls takes the usage its end reports.
func TestATasksEndCountsItsLastToolCalls(t *testing.T) {
	s, _, _, _ := openPeerSession(t)
	s.onTask("task_started", json.RawMessage(`{"task_id":"a","description":"one","is_backgrounded":true}`))
	s.onTask("task_progress", json.RawMessage(`{"task_id":"a","usage":{"tool_uses":1}}`))
	s.onTask("task_notification", json.RawMessage(`{"task_id":"a","status":"completed","usage":{"tool_uses":3},"summary":"done"}`))
	if got := s.background[0].ToolUses; got != 3 {
		t.Fatalf("finished task tool calls = %d, want 3", got)
	}
}

// TestAnAwaitedRunStaysOutOfTheBackgroundAsItStarts leaves a run a call
// waits on out of the background, though task_started says backgrounded.
func TestAnAwaitedRunStaysOutOfTheBackgroundAsItStarts(t *testing.T) {
	s, _, _, _ := openPeerSession(t)
	s.onLiveTasks(json.RawMessage(`{"tasks":[{"task_id":"a","run_id":"000000002-a1b2c3d4","awaited":true,"task_type":"local_agent","description":"synchronous followup"}]}`))
	if len(s.background) != 0 {
		t.Fatal("setup: awaited task was already shown")
	}
	s.onTask("task_started", json.RawMessage(`{"task_id":"a","run_id":"000000002-a1b2c3d4","awaited":true,"is_backgrounded":true,"task_type":"local_agent","description":"synchronous followup"}`))
	if n := (agent.Snapshot{Background: s.background}).BackgroundRunning(); n != 0 {
		t.Fatalf("%d awaited tasks counted as background", n)
	}
}
