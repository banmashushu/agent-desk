package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
