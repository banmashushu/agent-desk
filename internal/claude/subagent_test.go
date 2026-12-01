package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestLoadBackgroundTaskReadsSubagentJSONLAndMeta(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := "/Users/dev/project"
	providerID := "2dc4f47b-35d4-4ba8-958c-0fbea7678af6"
	taskID := "aa67c6b9f3695c082"

	subDir := filepath.Join(home, ".claude", "projects", encodeClaudeProjectDir(cwd), providerID, "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	metaJSON := `{"agentType":"general-purpose","description":"Fix paste bugs","pickedEffortModel":"claude-opus-5-5","finished":true}`
	if err := os.WriteFile(filepath.Join(subDir, "agent-"+taskID+".meta.json"), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	jsonl := strings.Join([]string{
		`{"isSidechain":true,"type":"user","cwd":"/Users/dev/project","message":{"role":"user","content":"Fix the paste bugs in view"}}`,
		`{"isSidechain":true,"type":"assistant","message":{"model":"claude-opus-5-5","usage":{"input_tokens":100,"cache_read_input_tokens":400,"output_tokens":50},"content":[{"type":"thinking","thinking":"Inspecting queue.go"},{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"go test ./internal/view/"}}]}}`,
		`{"isSidechain":true,"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"PASS\nok agent-desk/internal/view"}]}}`,
		`{"isSidechain":true,"type":"assistant","message":{"model":"claude-opus-5-5","content":[{"type":"tool_use","id":"tu2","name":"SubagentHandback","input":{"message":"## Result\nAll paste bugs fixed and tests pass."}}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(subDir, "agent-"+taskID+".jsonl"), []byte(jsonl), 0o644); err != nil {
		t.Fatal(err)
	}

	d := &Driver{}
	detail, err := d.LoadBackgroundTask(context.Background(), cwd, providerID, agent.BackgroundTask{ID: taskID})
	if err != nil {
		t.Fatal(err)
	}
	if detail.Model != "claude-opus-5-5" {
		t.Fatalf("model = %q, want claude-opus-5-5", detail.Model)
	}
	if detail.Prompt != "Fix the paste bugs in view" {
		t.Fatalf("prompt = %q", detail.Prompt)
	}
	if len(detail.Items) != 3 {
		t.Fatalf("items = %+v, want 3 (thinking, tool, handback agent report)", detail.Items)
	}
	if detail.Items[0].Kind != agent.ItemThinking || detail.Items[0].Text != "Inspecting queue.go" {
		t.Fatalf("item[0] = %+v", detail.Items[0])
	}
	if detail.Items[1].Kind != agent.ItemTool || !strings.Contains(detail.Items[1].Title, "go test ./internal/view/") || !strings.Contains(detail.Items[1].Text, "PASS") {
		t.Fatalf("item[1] = %+v", detail.Items[1])
	}
	if detail.Items[2].Kind != agent.ItemAgent || !strings.Contains(detail.Items[2].Text, "All paste bugs fixed") {
		t.Fatalf("item[2] = %+v", detail.Items[2])
	}
	if detail.Usage.Input != 500 || detail.Usage.Output != 50 {
		t.Fatalf("usage = %+v", detail.Usage)
	}
}

func TestLoadBackgroundTaskReadsPlainShellOutputFile(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "shell.log")
	if err := os.WriteFile(outPath, []byte("line 1\nserver ready on :8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := &Driver{}
	detail, err := d.LoadBackgroundTask(context.Background(), "", "", agent.BackgroundTask{
		ID:         "sh1",
		Kind:       "shell",
		OutputFile: outPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail.RawOutput, "server ready on :8080") {
		t.Fatalf("rawOutput = %q", detail.RawOutput)
	}
}
