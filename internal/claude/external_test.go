package claude

import (
	"context"
	"os"
	"path/filepath"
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
