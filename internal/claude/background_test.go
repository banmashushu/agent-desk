package claude

import (
	"testing"

	"agent-desk/internal/agent"
)

// inTurn starts a turn, as a result ends only one.
func inTurn(t *testing.T, s *session, p *peer) {
	t.Helper()
	go func() { _ = s.Send(ctxT(t), "go") }()
	p.read()
}

// tasks waits for the next report of the background tasks.
func tasks(t *testing.T, rec *recorder) []agent.BackgroundTask {
	t.Helper()
	return rec.next(t, is[agent.BackgroundTasks]).(agent.BackgroundTasks).Tasks
}

// running waits for the next report and counts the tasks it says run.
func running(t *testing.T, rec *recorder) int {
	t.Helper()
	return agent.Snapshot{Background: tasks(t, rec)}.BackgroundRunning()
}

// TestBackgroundTasksAreCounted counts the tasks Claude Code runs in the
// background, as its background agents and shells, until each ends: a
// turn's end is not theirs.
func TestBackgroundTasksAreCounted(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	inTurn(t, s, p)
	p.send(`{"type":"system","subtype":"task_started","task_id":"a1","task_type":"local_agent","is_backgrounded":true,"description":"fix gitx"}`)
	if n := running(t, rec); n != 1 {
		t.Fatalf("running = %d, want 1", n)
	}
	// A foreground agent the turn waits on is the turn's work.
	p.send(`{"type":"system","subtype":"task_started","task_id":"a2","task_type":"local_agent","is_backgrounded":false,"awaited":true}`)
	// A shell left running counts, as nothing waits on it.
	p.send(`{"type":"system","subtype":"task_started","task_id":"b1","task_type":"local_bash"}`)
	if n := running(t, rec); n != 2 {
		t.Fatalf("running = %d, want 2", n)
	}
	// The foreground agent sent to the background counts from then on.
	p.send(`{"type":"system","subtype":"task_updated","task_id":"a2","patch":{"is_backgrounded":true}}`)
	if n := running(t, rec); n != 3 {
		t.Fatalf("running = %d, want 3", n)
	}
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"started them"}`)
	p.send(`{"type":"system","subtype":"task_notification","task_id":"a1","status":"completed","summary":"done"}`)
	if n := running(t, rec); n != 2 {
		t.Fatalf("running = %d, want 2", n)
	}
	p.send(`{"type":"system","subtype":"task_updated","task_id":"a2","patch":{"status":"killed"}}`)
	if n := running(t, rec); n != 1 {
		t.Fatalf("running = %d, want 1", n)
	}
	p.send(`{"type":"system","subtype":"task_notification","task_id":"b1","status":"failed"}`)
	if n := running(t, rec); n != 0 {
		t.Fatalf("running = %d, want 0", n)
	}
}

// TestAForegroundTaskEndsWithItsTurn forgets a foreground task whose end
// went unreported once its turn is over: nothing runs it any more.
func TestAForegroundTaskEndsWithItsTurn(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	inTurn(t, s, p)
	p.send(`{"type":"system","subtype":"task_started","task_id":"a2","task_type":"local_agent","is_backgrounded":false}`)
	p.send(`{"type":"system","subtype":"task_started","task_id":"a3","task_type":"local_agent","is_backgrounded":true}`)
	if n := running(t, rec); n != 1 {
		t.Fatalf("running = %d, want 1", n)
	}
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`)
	p.send(`{"type":"system","subtype":"task_updated","task_id":"a2","patch":{"is_backgrounded":true}}`)
	p.send(`{"type":"system","subtype":"task_notification","task_id":"a3","status":"completed"}`)
	if n := running(t, rec); n != 0 {
		t.Fatalf("running = %d, want 0: the foreground task ended with its turn", n)
	}
}

// TestABackgroundTaskSaysWhatItDoes reports each background task's work as
// it goes, and keeps one that ended, with how it ended, until the user's
// next turn.
func TestABackgroundTaskSaysWhatItDoes(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	inTurn(t, s, p)
	p.send(`{"type":"system","subtype":"task_started","task_id":"a1","task_type":"local_agent","subagent_type":"general-purpose","is_backgrounded":true,"description":"Fix gitx rollback"}`)
	got := tasks(t, rec)
	if len(got) != 1 || got[0].Description != "Fix gitx rollback" || got[0].Kind != "general-purpose" || !got[0].Running() {
		t.Fatalf("tasks = %+v", got)
	}
	p.send(`{"type":"system","subtype":"task_progress","task_id":"a1","last_tool_name":"Bash","usage":{"tool_uses":7,"total_tokens":900,"duration_ms":4000}}`)
	if got = tasks(t, rec); got[0].LastTool != "Bash" || got[0].ToolUses != 7 {
		t.Fatalf("after progress = %+v", got)
	}
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"started"}`)
	p.send(`{"type":"system","subtype":"task_notification","task_id":"a1","status":"completed","summary":"2 fixes, tests pass"}`)
	got = tasks(t, rec)
	if len(got) != 1 || got[0].Running() || got[0].Status != "completed" || got[0].Summary != "2 fixes, tests pass" || got[0].Stopped.IsZero() {
		t.Fatalf("an ended task = %+v", got)
	}
	inTurn(t, s, p)
	if got = tasks(t, rec); len(got) != 0 {
		t.Fatalf("the user's turn kept %+v", got)
	}
}

// TestTheLiveSetDecidesWhatRuns takes Claude Code's set of live background
// tasks over the bookends: a task that leaves it ended though its end was
// never told, one first heard of in it runs, and ambient tasks and runs a
// call waits on are left out.
func TestTheLiveSetDecidesWhatRuns(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	inTurn(t, s, p)
	p.send(`{"type":"system","subtype":"task_started","task_id":"a1","task_type":"local_agent","subagent_type":"general-purpose","is_backgrounded":false,"description":"Fix gitx"}`)
	p.send(`{"type":"system","subtype":"background_tasks_changed","tasks":[` +
		`{"task_id":"a1","task_type":"local_agent","description":"Fix gitx"},` +
		`{"task_id":"m1","task_type":"monitor","description":"watch logs","ambient":true},` +
		`{"task_id":"w1","task_type":"local_agent","description":"waited on","awaited":true},` +
		`{"task_id":"b9","task_type":"local_bash","description":"npm run dev"}]}`)
	got := tasks(t, rec)
	if len(got) != 2 || got[0].ID != "a1" || got[1].ID != "b9" || got[1].Kind != "shell" || !got[1].Running() {
		t.Fatalf("tasks = %+v", got)
	}
	p.send(`{"type":"result","subtype":"success","is_error":false,"result":"started"}`)
	// a1 leaves the set with no notification: it ended.
	p.send(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b9","task_type":"local_bash","description":"npm run dev"}]}`)
	got = tasks(t, rec)
	if len(got) != 2 || got[0].Running() || !got[1].Running() {
		t.Fatalf("after a1 left = %+v", got)
	}
	// Its late notification still says how it ended.
	p.send(`{"type":"system","subtype":"task_notification","task_id":"a1","status":"failed","summary":"tests broke"}`)
	got = tasks(t, rec)
	if got[0].Status != "failed" || got[0].Summary != "tests broke" {
		t.Fatalf("a late end = %+v", got[0])
	}
	p.send(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
	if n := running(t, rec); n != 0 {
		t.Fatalf("running = %d, want 0", n)
	}
}

// TestATaskOutOfTheSetForAWhileKeepsWhatItDid keeps a paused task running
// though the set leaves it out, and a task that comes back to the set as
// it was, how far it got included.
func TestATaskOutOfTheSetForAWhileKeepsWhatItDid(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	inTurn(t, s, p)
	p.send(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a1","task_type":"local_agent","subagent_type":"general-purpose","description":"Fix gitx"},{"task_id":"a2","task_type":"local_agent","description":"Fix MCP"}]}`)
	tasks(t, rec)
	p.send(`{"type":"system","subtype":"task_progress","task_id":"a1","last_tool_name":"Edit","usage":{"tool_uses":4}}`)
	tasks(t, rec)
	p.send(`{"type":"system","subtype":"task_updated","task_id":"a2","patch":{"status":"paused"}}`)
	tasks(t, rec)
	// The set drops a1 (as a slow end would) and the paused a2.
	p.send(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
	got := tasks(t, rec)
	if got[0].Running() || !got[1].Running() {
		t.Fatalf("after the set emptied = %+v", got)
	}
	p.send(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a1","task_type":"local_agent","description":"Fix gitx"},{"task_id":"a2","task_type":"local_agent","description":"Fix MCP"}]}`)
	got = tasks(t, rec)
	if !got[0].Running() || got[0].ToolUses != 4 || got[0].LastTool != "Edit" || got[0].Kind != "general-purpose" {
		t.Fatalf("a1 came back as %+v", got[0])
	}
}

// TestANewForegroundRunOfAShownTaskIsNotBackgroundWork leaves a task out
// while a new run of it works in the foreground, until the set has it.
func TestANewForegroundRunOfAShownTaskIsNotBackgroundWork(t *testing.T) {
	s, p, rec, _ := openPeerSession(t)
	inTurn(t, s, p)
	p.send(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a1","task_type":"local_agent","description":"Fix gitx"}]}`)
	tasks(t, rec)
	p.send(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
	tasks(t, rec)
	p.send(`{"type":"system","subtype":"task_started","task_id":"a1","task_type":"local_agent","is_backgrounded":false,"awaited":true,"description":"Fix gitx again"}`)
	if got := tasks(t, rec); len(got) != 0 {
		t.Fatalf("a foreground run shows as background work: %+v", got)
	}
}
