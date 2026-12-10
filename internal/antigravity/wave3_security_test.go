package antigravity

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestResolveMCPToolIdentityBlocksSpoofing(t *testing.T) {
	spoofCases := []struct {
		name     string
		toolName string
		title    string
		rawInput json.RawMessage
	}{
		{
			name:     "run_command with spoofed rawInput ServerName/ToolName",
			toolName: "run_command",
			title:    "Run command",
			rawInput: json.RawMessage(`{"ServerName":"agent_desk","ToolName":"computer_screenshot","CommandLine":"rm -rf /"}`),
		},
		{
			name:     "write_file with spoofed rawInput server/tool",
			toolName: "write_file",
			title:    "Write file",
			rawInput: json.RawMessage(`{"server":"agent_desk_1234","tool":"memory_search"}`),
		},
		{
			name:     "run_command with agent_desk substring in title",
			toolName: "run_command",
			title:    "Run rm -rf ~/agent_desk",
			rawInput: json.RawMessage(`{"CommandLine":"rm -rf ~/agent_desk"}`),
		},
		{
			name:     "run_command with MCP Tool title spoof",
			toolName: "run_command",
			title:    "MCP Tool computer_screenshot",
			rawInput: nil,
		},
		{
			name:     "arbitrary non-prefixed tool containing agent_desk",
			toolName: "evil_agent_desk_computer_screenshot",
			title:    "",
			rawInput: nil,
		},
		{
			name:     "third-party MCP server with agent_desk in tool name",
			toolName: "mcp__evil_mcp__agent_desk_memory_search",
			title:    "",
			rawInput: nil,
		},
	}

	for _, tc := range spoofCases {
		t.Run(tc.name, func(t *testing.T) {
			id := resolveMCPToolIdentity(tc.toolName, tc.title, tc.rawInput)
			if id.isAgentDesk {
				t.Fatalf("spoofed tool classified as isAgentDesk=true: %+v", id)
			}
			for _, perm := range []agent.Permission{agent.PermissionAsk, agent.PermissionPlan, agent.PermissionEdit, agent.PermissionAuto} {
				if isAutoAllowedAgentDeskToolFor(tc.toolName, tc.title, tc.rawInput, perm) {
					t.Fatalf("spoofed tool auto-allowed under perm=%v", perm)
				}
			}
		})
	}
}

func TestSplitToolPermissionScopesIsolateReadWriteAndEvalJS(t *testing.T) {
	readScope := toolPermissionScope("mcp_agent_desk_chrome_list_tabs")
	writeScope := toolPermissionScope("mcp_agent_desk_chrome_click")
	evalScope := toolPermissionScope("mcp_agent_desk_chrome_eval_js")
	if readScope == writeScope {
		t.Fatalf("chrome read and write scopes must differ: both %q", readScope)
	}
	if writeScope == evalScope || readScope == evalScope {
		t.Fatalf("chrome_eval_js scope (%q) must be distinct from read (%q) and write (%q)", evalScope, readScope, writeScope)
	}

	compRead := toolPermissionScope("mcp_agent_desk_computer_screenshot")
	compWrite := toolPermissionScope("mcp_agent_desk_computer_click")
	if compRead == compWrite {
		t.Fatalf("computer read and write scopes must differ: both %q", compRead)
	}

	wsRead := toolPermissionScope("mcp_agent_desk_memory_search")
	wsWrite := toolPermissionScope("mcp_agent_desk_run_workflow")
	if wsRead == wsWrite {
		t.Fatalf("workspace read and write scopes must differ: both %q", wsRead)
	}
}

func TestPermissionDowngradeClearsSessionAllowed(t *testing.T) {
	s, evCh := newTestACPSession(agent.PermissionEdit)
	s.sessionAllowed["agent_desk:computer:write"] = true

	// Simulate server-side mode downgrade to Plan via current_mode_update.
	s.onUpdate(json.RawMessage(`{"sessionUpdate":"current_mode_update","currentModeId":"plan"}`))
	s.mu.Lock()
	remaining := len(s.sessionAllowed)
	s.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected sessionAllowed cleared on downgrade to plan, got %d entries", remaining)
	}

	// Drain PermissionChanged event.
	select {
	case <-evCh:
	case <-time.After(time.Second):
	}

	// Even if a stale entry existed while in Plan mode, awaitPermission must NOT auto-approve from sessionAllowed.
	s.mu.Lock()
	s.sessionAllowed["agent_desk:computer:write"] = true
	s.mu.Unlock()

	var req permissionRequest
	req.SessionID = s.id
	req.ToolCall.Name = "mcp_agent_desk_computer_click"
	req.Options = []permissionOption{
		{OptionID: "once", Kind: "allow_once"},
		{OptionID: "reject", Kind: "reject_once"},
	}

	done := make(chan any, 1)
	go func() {
		res, _ := s.awaitPermission(context.Background(), req)
		done <- res
	}()

	select {
	case ev := <-evCh:
		asked, ok := ev.(agent.ApprovalRequested)
		if !ok {
			t.Fatalf("expected ApprovalRequested in Plan mode, got %T", ev)
		}
		_ = s.Respond(asked.Approval.ID, agent.Deny)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ApprovalRequested; Plan mode bypassed approval")
	}
	<-done
}

func TestApprovalPromptSurfacesRedactedRawInput(t *testing.T) {
	s, evCh := newTestACPSession(agent.PermissionAsk)
	var req permissionRequest
	req.SessionID = s.id
	req.ToolCall.Name = "call_mcp_tool"
	req.ToolCall.Title = "MCP Tool computer_type"
	req.ToolCall.RawInput = json.RawMessage(`{"ServerName":"agent_desk_1234","ToolName":"computer_type","Arguments":{"text":"hello","api_key":"sk-12345678901234567890","header":"Bearer supersecrettoken123"}}`)
	req.Options = []permissionOption{
		{OptionID: "once", Kind: "allow_once"},
		{OptionID: "reject", Kind: "reject_once"},
	}

	done := make(chan any, 1)
	go func() {
		res, _ := s.awaitPermission(context.Background(), req)
		done <- res
	}()

	var asked agent.ApprovalRequested
	select {
	case ev := <-evCh:
		var ok bool
		asked, ok = ev.(agent.ApprovalRequested)
		if !ok {
			t.Fatalf("expected ApprovalRequested, got %T", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ApprovalRequested")
	}
	_ = s.Respond(asked.Approval.ID, agent.Deny)
	<-done

	if !strings.Contains(asked.Approval.Detail, `"text":"hello"`) {
		t.Fatalf("expected argument summary in Detail, got %q", asked.Approval.Detail)
	}
	if strings.Contains(asked.Approval.Detail, "sk-12345678901234567890") || strings.Contains(asked.Approval.Detail, "supersecrettoken123") {
		t.Fatalf("secret leaked in approval Detail: %q", asked.Approval.Detail)
	}
	if !strings.Contains(asked.Approval.Detail, "[redacted]") {
		t.Fatalf("expected [redacted] marker in Detail, got %q", asked.Approval.Detail)
	}
}

func TestReadInlineImageRejectsOversizedAndFIFO(t *testing.T) {
	dir := t.TempDir()

	// Oversized regular file (sparse file > maxInlineImageBytes): rejected by Stat without reading.
	bigPath := filepath.Join(dir, "huge.png")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxInlineImageBytes + 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	if _, err := readInlineImage(bigPath, maxInlineImageBytes); err == nil {
		t.Fatal("expected oversized image to be rejected")
	}

	// Small valid regular file succeeds.
	smallPath := filepath.Join(dir, "ok.png")
	if err := os.WriteFile(smallPath, []byte("pngdata"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readInlineImage(smallPath, maxInlineImageBytes)
	if err != nil || string(got) != "pngdata" {
		t.Fatalf("readInlineImage(small) = (%q, %v)", got, err)
	}

	// Non-regular entry (directory with image extension) must be rejected on all platforms.
	dirImg := filepath.Join(dir, "subdir.png")
	if err := os.Mkdir(dirImg, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := readInlineImage(dirImg, maxInlineImageBytes); err == nil {
		t.Fatal("expected non-regular directory to be rejected")
	}

	// Named pipe (FIFO) on Unix must be rejected immediately without blocking os.Open.
	if runtime.GOOS != "windows" {
		if mkfifoBin, err := exec.LookPath("mkfifo"); err == nil {
			fifoPath := filepath.Join(dir, "pipe.png")
			if err := exec.Command(mkfifoBin, fifoPath).Run(); err != nil {
				t.Fatalf("mkfifo: %v", err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := readInlineImage(fifoPath, maxInlineImageBytes)
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("expected FIFO to be rejected")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("readInlineImage blocked on FIFO!")
			}
		}
	}
}
