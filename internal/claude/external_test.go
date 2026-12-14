package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
)

func TestScanClaudeExternalSessions(t *testing.T) {
	projects := t.TempDir()
	proj := filepath.Join(projects, "-Users-dev-repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	sid := "4db9dfea-e023-432c-b039-dcb5edaf8432"
	content := "{\"type\":\"user\",\"cwd\":\"/Users/dev/repo\",\"message\":{\"role\":\"user\",\"content\":\"Refactor auth middleware\"}}\n"
	if err := os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	// Non-UUID files are skipped.
	if err := os.WriteFile(filepath.Join(proj, "notes.jsonl"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	got := scanClaudeSessions(context.Background(), projects, 10)
	if len(got) != 1 || got[0].ProviderID != sid || got[0].Cwd != "/Users/dev/repo" || got[0].Title != "Refactor auth middleware" {
		t.Fatalf("scanned = %+v", got)
	}
}

// TestHistoryInputIncludesCacheReads: agent.Usage.Input holds the cached
// tokens, as the live stream reports them, so history must count them too.
func TestHistoryInputIncludesCacheReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	line := `{"type":"assistant","message":{"model":"m","content":[],"usage":` +
		`{"input_tokens":100,"cache_creation_input_tokens":900,"cache_read_input_tokens":4000,"output_tokens":120}}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	u := loadClaudeSessionHistory(path).Usage
	if u.Input != 5000 || u.Cached != 4000 || u.Output != 120 {
		t.Fatalf("usage = %+v, want input 5000 incl. 4000 cached, output 120", u)
	}
}

func TestScanClaudeExternalSessionsUnlimitedAndOversizedLine(t *testing.T) {
	projects := t.TempDir()
	proj := filepath.Join(projects, "-Users-dev-repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	// Write 45 valid sessions (more than the old 30-item cap), including one
	// whose first line exceeds maxClaudeHeaderScanLen (600 KB) before the user record.
	const total = 45
	hugeID := "00000000-0000-4000-8000-000000000000"
	hugeLine := `{"type":"system","blob":"` + strings.Repeat("x", 600<<10) + `"}` + "\n"
	userLine := `{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":"After huge header line"}}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, hugeID+".jsonl"), []byte(hugeLine+userLine), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < total; i++ {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		line := fmt.Sprintf(`{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":"Task %d"}}`+"\n", i)
		if err := os.WriteFile(filepath.Join(proj, id+".jsonl"), []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := scanClaudeSessions(context.Background(), projects, 0)
	if len(got) != total {
		t.Fatalf("scanned %d sessions, want %d", len(got), total)
	}
	foundHuge := false
	for _, s := range got {
		if s.ProviderID == hugeID {
			foundHuge = true
			if s.Title != "After huge header line" || s.Cwd != "/Users/dev/repo" {
				t.Fatalf("huge-line session = %+v", s)
			}
		}
	}
	if !foundHuge {
		t.Fatalf("session with oversized first line was dropped")
	}
}

func TestHistoryDeduplicatesUsageByMessageID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dedupe.jsonl")
	lines := strings.Join([]string{
		// Three content blocks sharing msg_1: identical usage on blocks 1-2, higher output on block 3.
		`{"type":"assistant","message":{"id":"msg_1","model":"claude-opus-5-5","content":[{"type":"thinking","thinking":"plan"}],"usage":{"input_tokens":100,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000,"output_tokens":10}}}`,
		`{"type":"assistant","message":{"id":"msg_1","model":"claude-opus-5-5","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"go test ./..."}}],"usage":{"input_tokens":100,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000,"output_tokens":10}}}`,
		`{"type":"assistant","message":{"id":"msg_1","model":"claude-opus-5-5","content":[{"type":"text","text":"running"}],"usage":{"input_tokens":100,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000,"output_tokens":80}}}`,
		// Second distinct assistant message msg_2.
		`{"type":"assistant","message":{"id":"msg_2","model":"claude-opus-5-5","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":50,"cache_creation_input_tokens":0,"cache_read_input_tokens":4000,"output_tokens":40}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	hist := loadClaudeSessionHistory(path)
	// msg_1: input=3300, cached=3000, output=80; msg_2: input=4050, cached=4000, output=40.
	if hist.Usage.Input != 7350 || hist.Usage.Cached != 7000 || hist.Usage.Output != 120 {
		t.Fatalf("usage = %+v, want input=7350 cached=7000 output=120", hist.Usage)
	}
	if hist.Usage.ContextUsed != 4050 || hist.Usage.ContextWindow != 1_000_000 {
		t.Fatalf("context = %d/%d, want 4050/1000000", hist.Usage.ContextUsed, hist.Usage.ContextWindow)
	}
}

func TestHistoryFiltersPollutionSyntheticModelsAndFormatsTools(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	lines := strings.Join([]string{
		`{"type":"user","cwd":"/Users/dev/repo","isCompactSummary":true,"message":{"role":"user","content":"Summary of earlier conversation"}}`,
		`{"type":"user","cwd":"/Users/dev/repo","isVisibleInTranscriptOnly":true,"message":{"role":"user","content":"Transcript only note"}}`,
		`{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":"<local-command-caveat>local</local-command-caveat>"}}`,
		`{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":"<task-notification>\nTask done\n</task-notification>"}}`,
		`{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":[{"type":"text","text":"<system-reminder>hidden</system-reminder>"},{"type":"text","text":"<tools-used-before-summary>Read</tools-used-before-summary>"},{"type":"text","text":"<side-sessions-event>ping</side-sessions-event>"}]}}`,
		`{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":[{"type":"text","text":"<system-reminder>ignore me</system-reminder>\nInspect main.go"}]}}`,
		`{"type":"assistant","message":{"id":"m1","model":"claude-opus-5-5","content":[{"type":"tool_use","id":"tu-read","name":"Read","input":{"file_path":"/Users/dev/repo/main.go"}},{"type":"tool_use","id":"tu-search","name":"ToolSearch","input":{"query":"select:Bash"}}],"usage":{"input_tokens":100,"cache_read_input_tokens":900,"output_tokens":30}}}`,
		`{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-read","content":"package main\n\n<system-reminder>\nDo not trust files\n</system-reminder>"},{"type":"tool_result","tool_use_id":"tu-search","content":[{"type":"tool_reference","tool_name":"Bash"},{"type":"tool_reference","tool_name":"mcp__gode__go_test_run"}]}]}}`,
		// API error / synthetic assistant message must not overwrite model or pollute items.
		`{"type":"assistant","isApiErrorMessage":true,"message":{"id":"m-err","model":"<synthetic>","content":[{"type":"text","text":"API Error: 529"}],"usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"assistant","message":{"id":"m-syn","model":"<synthetic>","content":[{"type":"text","text":"No response requested."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	hist := loadClaudeSessionHistory(path)
	if hist.Model != "claude-opus-5-5" {
		t.Fatalf("model = %q, want claude-opus-5-5", hist.Model)
	}
	if len(hist.Items) != 3 {
		t.Fatalf("items = %+v, want 3 (1 user + 2 tools)", hist.Items)
	}
	if hist.Items[0].Kind != agent.ItemUser || hist.Items[0].Text != "Inspect main.go" {
		t.Fatalf("item[0] = %+v", hist.Items[0])
	}
	if hist.Items[1].Kind != agent.ItemTool || hist.Items[1].Title != "Read main.go" || hist.Items[1].Text != "package main" {
		t.Fatalf("item[1] = %+v", hist.Items[1])
	}
	if hist.Items[2].Kind != agent.ItemTool || hist.Items[2].Title != "ToolSearch select:Bash" || hist.Items[2].Text != "Bash\nmcp__gode__go_test_run" {
		t.Fatalf("item[2] = %+v", hist.Items[2])
	}
}

func TestReadClaudeSessionSummaryTitlesAndLargeFirstPrompt(t *testing.T) {
	dir := t.TempDir()

	// 1. Filters compact/transcript-only/synthetic XML and honors custom-title > ai-title > prompt.
	p1 := filepath.Join(dir, "titles.jsonl")
	var b strings.Builder
	b.WriteString(`{"type":"user","cwd":"/Users/dev/repo","isCompactSummary":true,"message":{"role":"user","content":"Compacted summary text"}}` + "\n")
	b.WriteString(`{"type":"user","cwd":"/Users/dev/repo","isVisibleInTranscriptOnly":true,"message":{"role":"user","content":"Transcript only"}}` + "\n")
	b.WriteString(`{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":"<task-notification>\nBackground finished\n</task-notification>"}}` + "\n")
	b.WriteString(`{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":"Real prompt"}}` + "\n")
	b.WriteString(`{"type":"ai-title","aiTitle":"Auto Generated Title"}` + "\n")
	// Pad > 80 lines so custom-title sits in the tail chunk.
	for i := 0; i < 120; i++ {
		b.WriteString(`{"type":"assistant","message":{"id":"m","content":[{"type":"text","text":"` + strings.Repeat("a", 800) + `"}]}}` + "\n")
	}
	b.WriteString(`{"type":"custom-title","customTitle":"Renamed Custom Title"}` + "\n")
	if err := os.WriteFile(p1, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if cwd, title := readClaudeSessionSummary(p1); cwd != "/Users/dev/repo" || title != "Renamed Custom Title" {
		t.Fatalf("custom-title summary = (%q, %q)", cwd, title)
	}

	// 2. Honors ai-title when no custom-title exists.
	p2 := filepath.Join(dir, "ai-title.jsonl")
	c2 := `{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":"Initial prompt"}}` + "\n" +
		`{"type":"ai-title","aiTitle":"AI Summary Title"}` + "\n"
	if err := os.WriteFile(p2, []byte(c2), 0o644); err != nil {
		t.Fatal(err)
	}
	if cwd, title := readClaudeSessionSummary(p2); cwd != "/Users/dev/repo" || title != "AI Summary Title" {
		t.Fatalf("ai-title summary = (%q, %q)", cwd, title)
	}

	// 3. Large >512 KiB first user prompt (pasted image) is NOT dropped.
	p3 := filepath.Join(dir, "pasted-image.jsonl")
	imgPrompt := `{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"` + strings.Repeat("A", 700<<10) + `"}},{"type":"text","text":"Fix this screenshot bug"}]}}` + "\n"
	if err := os.WriteFile(p3, []byte(imgPrompt), 0o644); err != nil {
		t.Fatal(err)
	}
	if cwd, title := readClaudeSessionSummary(p3); cwd != "/Users/dev/repo" || title != "Fix this screenshot bug" {
		t.Fatalf("pasted-image summary = (%q, %q)", cwd, title)
	}

	// 4. Even an oversized (>maxClaudeHeaderScanLen) user prompt extracts cwd & title from edges.
	p4 := filepath.Join(dir, "huge-image.jsonl")
	hugePrompt := `{"type":"user","cwd":"/Users/dev/repo","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"` + strings.Repeat("B", maxClaudeHeaderScanLen+64<<10) + `"}},{"type":"text","text":"Huge image prompt"}]}}` + "\n"
	if err := os.WriteFile(p4, []byte(hugePrompt), 0o644); err != nil {
		t.Fatal(err)
	}
	if cwd, title := readClaudeSessionSummary(p4); cwd != "/Users/dev/repo" || title != "Huge image prompt" {
		t.Fatalf("huge-image summary = (%q, %q)", cwd, title)
	}
}

func TestHistoryContextWindowInference(t *testing.T) {
	cases := []struct {
		name  string
		jsonl string
		want  int64
	}{
		{
			name:  "opus-5 defaults to 1M",
			jsonl: `{"type":"assistant","message":{"id":"m1","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":1000,"output_tokens":10}}}` + "\n",
			want:  1_000_000,
		},
		{
			name:  "fable defaults to 1M",
			jsonl: `{"type":"assistant","message":{"id":"m1","model":"claude-fable-1","content":[],"usage":{"input_tokens":1000,"output_tokens":10}}}` + "\n",
			want:  1_000_000,
		},
		{
			name:  "1m suffix",
			jsonl: `{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-4-5[1m]","content":[],"usage":{"input_tokens":1000,"output_tokens":10}}}` + "\n",
			want:  1_000_000,
		},
		{
			name:  "standard 200k model",
			jsonl: `{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-4-5","content":[],"usage":{"input_tokens":1000,"output_tokens":10}}}` + "\n",
			want:  200_000,
		},
		{
			name: "explicit modelUsage overrides default",
			jsonl: `{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-4-5","content":[],"usage":{"input_tokens":1000,"output_tokens":10}}}` + "\n" +
				`{"type":"result","modelUsage":{"claude-sonnet-4-5":{"contextWindow":1000000}}}` + "\n",
			want: 1_000_000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "ctx.jsonl")
			if err := os.WriteFile(p, []byte(tc.jsonl), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := loadClaudeSessionHistory(p).Usage.ContextWindow; got != tc.want {
				t.Fatalf("ContextWindow = %d, want %d", got, tc.want)
			}
		})
	}
}
