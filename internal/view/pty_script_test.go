package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

// TestAQuickScriptRunsInATabOfItsOwn starts a script in a fresh shell tab,
// so it is typed to no program that holds the active tab and joins no half
// typed command there.
func TestAQuickScriptRunsInATabOfItsOwn(t *testing.T) {
	dir := t.TempDir()
	m := NewModel(newFakeCore())
	s := agent.Snapshot{ID: "s-claude", Cwd: dir}
	busy := m.openPTYTab(s)
	if busy == nil {
		t.Skip("no PTY here")
	}
	t.Cleanup(m.CloseTerminals)
	m.runQuickScript(s, "echo done > made-by-script")
	ps := m.ptyOf(s.ID)
	if len(ps.tabs) != 2 || ps.tabs[ps.active] == busy {
		t.Fatalf("tabs = %d, active %d: the script went to the busy tab", len(ps.tabs), ps.active)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(filepath.Join(dir, "made-by-script")); err == nil {
			clean := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(string(b), "\xff\xfe"), "\x00", ""))
			if clean == "done" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the script never ran")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
