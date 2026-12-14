package antigravity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestExtractToolOutputDiffBlocksAndContentFallback(t *testing.T) {
	// 1. Edit diff block in ACP content array produces unified diff with @@ hunk header.
	diffContent := json.RawMessage(`[
		{"type":"diff","path":"pkg/foo.go","oldText":"line1\noldLine\nline3\n","newText":"line1\nnewLine\nline3\n"}
	]`)
	got := extractToolOutput(diffContent)
	for _, want := range []string{"--- a/pkg/foo.go", "+++ b/pkg/foo.go", "@@ -1,3 +1,3 @@", " line1", "-oldLine", "+newLine", " line3"} {
		if !strings.Contains(got, want) {
			t.Fatalf("diff output missing %q:\n%s", want, got)
		}
	}

	// 2. New-file diff (empty oldText) and delete-file diff (empty newText).
	newFileDiff := extractToolOutput(json.RawMessage(`[{"type":"diff","path":"new.txt","oldText":"","newText":"hello\nworld\n"}]`))
	if !strings.Contains(newFileDiff, "--- /dev/null") || !strings.Contains(newFileDiff, "+++ b/new.txt") || !strings.Contains(newFileDiff, "@@ -0,0 +1,2 @@") || !strings.Contains(newFileDiff, "+hello") {
		t.Fatalf("unexpected new-file diff:\n%s", newFileDiff)
	}
	delFileDiff := extractToolOutput(json.RawMessage(`[{"type":"diff","path":"old.txt","oldText":"gone\n","newText":""}]`))
	if !strings.Contains(delFileDiff, "--- a/old.txt") || !strings.Contains(delFileDiff, "+++ /dev/null") || !strings.Contains(delFileDiff, "@@ -1,1 +0,0 @@") || !strings.Contains(delFileDiff, "-gone") {
		t.Fatalf("unexpected delete-file diff:\n%s", delFileDiff)
	}

	// 3. onToolCall falls back to content when rawOutput is non-empty JSON with no extractable text.
	var completed []agent.ItemCompleted
	s := &acpSession{
		onEvent: func(e agent.Event) {
			if ic, ok := e.(agent.ItemCompleted); ok {
				completed = append(completed, ic)
			}
		},
		tools: map[string]toolState{},
	}
	s.onUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call",
		"toolCallId": "tc-diff",
		"name": "edit_file",
		"title": "Edit pkg/foo.go",
		"status": "completed",
		"rawOutput": {"exitCode": 0, "applied": true},
		"content": [{"type":"diff","path":"pkg/foo.go","oldText":"a\nb\n","newText":"a\nc\n"}]
	}`))
	if len(completed) != 1 {
		t.Fatalf("completed = %+v, want 1", completed)
	}
	if !strings.Contains(completed[0].Item.Text, "--- a/pkg/foo.go") || !strings.Contains(completed[0].Item.Text, "-b") || !strings.Contains(completed[0].Item.Text, "+c") {
		t.Fatalf("expected content diff fallback, got %q", completed[0].Item.Text)
	}

	// 4. historyCollector.recordTool preserves content diff blocks and args-only inputs.
	col := newHistoryCollector()
	col.onUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call",
		"toolCallId": "tc-hist-1",
		"name": "edit_file",
		"args": {"path": "pkg/bar.go"},
		"status": "in_progress"
	}`))
	col.onUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call_update",
		"toolCallId": "tc-hist-1",
		"status": "completed",
		"rawOutput": {"ok": true},
		"content": [{"type":"diff","path":"pkg/bar.go","oldText":"x\n","newText":"y\n"}]
	}`))
	items, _, _, _ := col.finish()
	if len(items) != 1 {
		t.Fatalf("history items = %+v, want 1", items)
	}
	if items[0].Title != "edit_file: pkg/bar.go" {
		t.Fatalf("history tool title = %q, want %q", items[0].Title, "edit_file: pkg/bar.go")
	}
	if !strings.Contains(items[0].Text, "--- a/pkg/bar.go") || !strings.Contains(items[0].Text, "-x") || !strings.Contains(items[0].Text, "+y") {
		t.Fatalf("history tool diff text = %q", items[0].Text)
	}
}

func TestInterruptCancelsPendingPermissionAndKeepsSessionOpen(t *testing.T) {
	c, srv := newMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initDone := make(chan error, 1)
	go func() { initDone <- c.Initialize(ctx, "0.1.0") }()
	srv.reply(srv.read(), map[string]any{"protocolVersion": 1})
	if err := <-initDone; err != nil {
		t.Fatal(err)
	}

	events := make(chan agent.Event, 32)
	drv := NewDriver(func(context.Context) (*Client, error) { return c, nil })
	startCh := make(chan agent.Session, 1)
	startErr := make(chan error, 1)
	go func() {
		s, err := drv.Start(ctx, agent.StartOptions{
			Cwd:     "/repo",
			OnEvent: func(ev agent.Event) { events <- ev },
		})
		if err != nil {
			startErr <- err
			return
		}
		startCh <- s
	}()
	srv.reply(srv.read(), map[string]any{"sessionId": "acp-int"})
	var sess agent.Session
	select {
	case err := <-startErr:
		t.Fatal(err)
	case sess = <-startCh:
	}
	defer sess.Close()

	if err := sess.Send(ctx, "run command"); err != nil {
		t.Fatal(err)
	}
	promptReq := srv.read()
	if promptReq["method"] != "session/prompt" {
		t.Fatalf("method = %v", promptReq["method"])
	}

	// Server sends a blocking permission request.
	srv.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      "perm-int-1",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "acp-int",
			"toolCall": map[string]any{
				"toolCallId": "tc-int-1",
				"name":       "run_command",
				"title":      "rm -rf /tmp/x",
				"kind":       "execute",
			},
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		},
	})

	// Wait for ApprovalRequested.
	var approvalID string
	for approvalID == "" {
		select {
		case ev := <-events:
			if ar, ok := ev.(agent.ApprovalRequested); ok {
				approvalID = ar.Approval.ID
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for ApprovalRequested")
		}
	}

	// Interrupt while permission is pending (in a goroutine since mock io.Pipe is unbuffered).
	intErr := make(chan error, 1)
	go func() { intErr <- sess.Interrupt(ctx) }()

	// Server must receive both the cancelled permission RPC reply and session/cancel.
	var sawCancelledOutcome, sawSessionCancel bool
	for !(sawCancelledOutcome && sawSessionCancel) {
		msg := srv.read()
		if msg["id"] == "perm-int-1" {
			res, _ := msg["result"].(map[string]any)
			outcome, _ := res["outcome"].(map[string]any)
			if outcome["outcome"] != "cancelled" {
				t.Fatalf("permission outcome = %v, want cancelled", outcome)
			}
			sawCancelledOutcome = true
		} else if msg["method"] == "session/cancel" {
			sawSessionCancel = true
		}
	}
	if err := <-intErr; err != nil {
		t.Fatalf("Interrupt: %v", err)
	}

	// Server ends the cancelled prompt turn.
	srv.reply(promptReq, map[string]any{"stopReason": "cancelled"})

	// Verify ApprovalResolved and TurnEnded(StatusInterrupted) were emitted.
	var sawResolved, sawInterrupted bool
	for !(sawResolved && sawInterrupted) {
		select {
		case ev := <-events:
			switch e := ev.(type) {
			case agent.ApprovalResolved:
				if e.ID == approvalID {
					sawResolved = true
				}
			case agent.TurnEnded:
				if e.Status != agent.StatusInterrupted {
					t.Fatalf("turn status = %v, want StatusInterrupted", e.Status)
				}
				sawInterrupted = true
			}
		case <-ctx.Done():
			t.Fatalf("timed out: resolved=%v interrupted=%v", sawResolved, sawInterrupted)
		}
	}

	// Session must still be open and able to run a subsequent turn!
	if err := sess.Send(ctx, "next turn"); err != nil {
		t.Fatalf("Send after Interrupt failed (session should stay open): %v", err)
	}
	promptReq2 := srv.read()
	if promptReq2["method"] != "session/prompt" {
		t.Fatalf("second turn method = %v, want session/prompt", promptReq2["method"])
	}
	srv.reply(promptReq2, map[string]any{"stopReason": "end_turn"})
	for {
		select {
		case ev := <-events:
			if te, ok := ev.(agent.TurnEnded); ok {
				if te.Status != agent.StatusDone {
					t.Fatalf("second turn status = %v, want StatusDone", te.Status)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for second turn")
		}
	}
}

func TestSparseToolCallUpdateEmitsPlanUpdatedAndKeepsTitle(t *testing.T) {
	var plans []agent.PlanUpdated
	var completed []agent.ItemCompleted
	s := &acpSession{
		onEvent: func(e agent.Event) {
			switch ev := e.(type) {
			case agent.PlanUpdated:
				plans = append(plans, ev)
			case agent.ItemCompleted:
				completed = append(completed, ev)
			}
		},
		tools: map[string]toolState{},
	}

	// Frame 1: initial tool_call has name/title, no rawInput yet.
	s.onUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call",
		"toolCallId": "tc-sparse-steps",
		"name": "update_steps",
		"title": "Run update_steps",
		"status": "in_progress"
	}`))
	if len(plans) != 0 {
		t.Fatalf("unexpected early plans: %+v", plans)
	}

	// Frame 2: sparse tool_call_update omits name/title and delivers args.
	s.onUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call_update",
		"toolCallId": "tc-sparse-steps",
		"status": "completed",
		"args": {
			"steps": [
				{"title": "Inspect code", "status": "done"},
				{"title": "Apply fix", "status": "in_progress"}
			]
		}
	}`))
	if len(plans) != 1 || len(plans[0].Steps) != 2 || plans[0].Steps[0].Title != "Inspect code" || plans[0].Steps[1].Status != agent.StepInProgress {
		t.Fatalf("sparse update_steps plans = %+v", plans)
	}
	if len(completed) != 1 || completed[0].Item.Title != "Run update_steps" {
		t.Fatalf("completed tool title = %+v, want 'Run update_steps'", completed)
	}

	// Same sparse sequence in historyCollector.
	col := newHistoryCollector()
	col.onUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call",
		"toolCallId": "tc-hist-plan",
		"name": "update_plan",
		"title": "Run update_plan",
		"status": "in_progress"
	}`))
	col.onUpdate(json.RawMessage(`{
		"sessionUpdate": "tool_call_update",
		"toolCallId": "tc-hist-plan",
		"status": "completed",
		"rawInput": {
			"plan": [
				{"step": "Check history", "status": "completed"},
				{"step": "Verify tests", "status": "pending"}
			]
		}
	}`))
	items, _, steps, _ := col.finish()
	if len(steps) != 2 || steps[0].Title != "Check history" || steps[0].Status != agent.StepDone {
		t.Fatalf("historyCollector sparse steps = %+v", steps)
	}
	if len(items) != 1 || items[0].Title != "Run update_plan" {
		t.Fatalf("historyCollector sparse item = %+v", items)
	}
}

func TestLazyACPDriverDoesNotSpawnBeforeSessionStartAndNoAntigravitySkillLeak(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses /bin/sh")
	}
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "spawned")
	script := filepath.Join(tmp, "fake-acp")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	drv := NewLazyACPDriver(ServerOptions{
		Name: "OpenCode",
		Path: script,
		Args: []string{},
	})
	defer drv.Close()

	ctx := context.Background()
	if ext, err := drv.ListExternal(ctx); err != nil || ext != nil {
		t.Fatalf("ListExternal before start = %v, %v; want nil, nil", ext, err)
	}
	if skills, err := drv.Skills(ctx, tmp); err != nil || skills != nil {
		t.Fatalf("Skills before start = %v, %v; want nil, nil", skills, err)
	}
	if models, err := drv.Models(ctx); err != nil || models != nil {
		t.Fatalf("Models before start = %v, %v; want nil, nil", models, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("LazyACPDriver spawned ACP server during ListExternal/Skills/Models before any session started")
	}

	// Verify Antigravity skills do not leak into a generic ACP driver.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	agySkillDir := filepath.Join(fakeHome, ".gemini", "antigravity-cli", "skills", "agy-only")
	if err := os.MkdirAll(agySkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agySkillDir, "SKILL.md"), []byte("---\nname: agy-only\ndescription: Antigravity only\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agyBuiltinDir := filepath.Join(fakeHome, ".gemini", "antigravity-cli", "builtin", "skills", "agy-builtin")
	if err := os.MkdirAll(agyBuiltinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyBuiltinDir, "SKILL.md"), []byte("---\nname: agy-builtin\ndescription: Antigravity builtin\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sharedSkillDir := filepath.Join(fakeHome, ".agents", "skills", "shared-skill")
	if err := os.MkdirAll(sharedSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedSkillDir, "SKILL.md"), []byte("---\nname: shared-skill\ndescription: Shared\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Mock client for generic ACP agent with custom source.
	c2sR, c2sW := ioPipeCloser()
	s2cR, s2cW := ioPipeCloser()
	genericClient := NewClient(pipeRWC{Reader: s2cR, WriteCloser: c2sW, closeR: s2cR.Close}, Options{Source: "opencode"})
	defer func() {
		_ = genericClient.Close()
		_ = s2cW.Close()
		_ = c2sR.Close()
	}()
	genericClient.maybeCacheCommands(json.RawMessage(`{
		"sessionUpdate": "available_commands_update",
		"availableCommands": [{"name": "review", "description": "Review code"}]
	}`))

	genericSkills := drv.Driver.skillsForClient(genericClient, tmp)
	var sawReview, sawShared bool
	for _, sk := range genericSkills {
		if sk.Name == "agy-only" || sk.Name == "agy-builtin" {
			t.Fatalf("generic ACP driver leaked Antigravity skill %+v", sk)
		}
		if sk.Source == "antigravity" {
			t.Fatalf("generic ACP driver tagged skill with antigravity source: %+v", sk)
		}
		if sk.Name == "review" {
			if sk.Source != "opencode" {
				t.Fatalf("review skill source = %q, want opencode", sk.Source)
			}
			sawReview = true
		}
		if sk.Name == "shared-skill" {
			sawShared = true
		}
	}
	if !sawReview || !sawShared {
		t.Fatalf("genericSkills missing expected skills (review=%v shared=%v): %+v", sawReview, sawShared, genericSkills)
	}

	// Meanwhile, the real Antigravity driver DOES include Antigravity skills.
	agyDrv := NewDriver(nil)
	agySkills, err := agyDrv.Skills(ctx, tmp)
	if err != nil {
		t.Fatal(err)
	}
	var sawAgyOnly, sawAgyBuiltin bool
	for _, sk := range agySkills {
		if sk.Name == "agy-only" {
			sawAgyOnly = true
		}
		if sk.Name == "agy-builtin" {
			sawAgyBuiltin = true
		}
	}
	if !sawAgyOnly || !sawAgyBuiltin {
		t.Fatalf("Antigravity driver missing own skills (agy-only=%v agy-builtin=%v): %+v", sawAgyOnly, sawAgyBuiltin, agySkills)
	}
}

func ioPipeCloser() (*os.File, *os.File) {
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	return r, w
}

func TestConfigOptionUpdateEmitsModelAndModeChanges(t *testing.T) {
	drv := NewDriver(nil)
	var events []agent.Event
	s := newACPSession(nil, "acp-cfg", func(ev agent.Event) { events = append(events, ev) })
	s.model = "gemini-4-neon"
	s.perm = agent.PermissionAsk
	s.onModels = drv.cacheModels

	s.onUpdate(json.RawMessage(`{
		"sessionUpdate": "config_option_update",
		"configOptions": [
			{
				"id": "model",
				"category": "model",
				"currentValue": "claude-opus-5-5",
				"options": [
					{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
					{"value": "claude-opus-5-5", "name": "Claude Opus 5.5"}
				]
			},
			{
				"id": "thought_level",
				"category": "thought_level",
				"currentValue": "high",
				"options": [
					{"value": "low", "name": "Low"},
					{"value": "high", "name": "High"}
				]
			},
			{
				"id": "mode",
				"category": "mode",
				"currentValue": "accept-edits"
			}
		]
	}`))

	var sawModel, sawPerm bool
	for _, ev := range events {
		switch e := ev.(type) {
		case agent.SessionStarted:
			if e.ProviderID == "acp-cfg" && e.Model == "claude-opus-5-5" {
				sawModel = true
			}
		case agent.PermissionChanged:
			if e.Permission == agent.PermissionEdit && e.Allowed {
				sawPerm = true
			}
		}
	}
	if !sawModel || !sawPerm {
		t.Fatalf("expected model and permission change events, got %+v", events)
	}
	if s.effort != "high" {
		t.Fatalf("effort = %q, want high", s.effort)
	}
	if cached := drv.cachedModels(); len(cached) != 2 || !cached[1].IsDefault {
		t.Fatalf("cached models = %+v", cached)
	}

	// Repeating the same config_option_update should not emit duplicate events.
	before := len(events)
	s.onUpdate(json.RawMessage(`{
		"sessionUpdate": "config_option_update",
		"configOptions": [
			{"id": "model", "category": "model", "currentValue": "claude-opus-5-5"},
			{"id": "mode", "category": "mode", "currentValue": "accept-edits"}
		]
	}`))
	if len(events) != before {
		t.Fatalf("duplicate config_option_update emitted extra events: %+v", events[before:])
	}
}

func TestResumeDoesNotMaskLoadError(t *testing.T) {
	c, srv := newMockPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initDone := make(chan error, 1)
	go func() { initDone <- c.Initialize(ctx, "0.1.0") }()
	srv.reply(srv.read(), map[string]any{"protocolVersion": 1})
	if err := <-initDone; err != nil {
		t.Fatal(err)
	}

	drv := NewDriver(func(context.Context) (*Client, error) { return c, nil })
	errCh := make(chan error, 1)
	go func() {
		_, err := drv.Resume(ctx, "sess-missing", agent.StartOptions{Cwd: "/repo"})
		errCh <- err
	}()

	req1 := srv.read()
	if req1["method"] != "session/resume" {
		t.Fatalf("req1 method = %v, want session/resume", req1["method"])
	}
	srv.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      req1["id"],
		"error":   map[string]any{"code": -32601, "message": "resume unsupported"},
	})

	req2 := srv.read()
	if req2["method"] != "session/load" {
		t.Fatalf("req2 method = %v, want session/load", req2["method"])
	}
	srv.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      req2["id"],
		"error":   map[string]any{"code": -32000, "message": "session file corrupted"},
	})

	err := <-errCh
	if err == nil {
		t.Fatal("expected error when both session/resume and session/load fail")
	}
	if !strings.Contains(err.Error(), "session file corrupted") {
		t.Fatalf("Resume masked session/load error: %v", err)
	}
	if !strings.Contains(err.Error(), "resume unsupported") {
		t.Fatalf("Resume dropped session/resume context: %v", err)
	}
}
