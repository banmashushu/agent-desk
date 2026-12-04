package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// blockDir moves dir aside and puts a regular file in its place, so
// nothing can be written in it, on any system and as any user; restore puts
// it back.
func blockDir(t *testing.T, dir string) (restore func()) {
	t.Helper()
	aside := dir + ".aside"
	if err := os.Rename(dir, aside); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := false
	restore = func() {
		if done {
			return
		}
		done = true
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(aside, dir); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(restore)
	return restore
}

func mustGet(t *testing.T, cp *workspaceControlPlane, root, key string) (string, bool) {
	t.Helper()
	v, ok, err := cp.KVGet(root, key)
	if err != nil {
		t.Fatalf("KVGet(%s, %s): %v", root, key, err)
	}
	return v, ok
}

func reopen(t *testing.T, path string) *workspaceControlPlane {
	t.Helper()
	cp := newWorkspaceControlPlane(nil)
	if err := cp.attachBlackboard(path); err != nil {
		t.Fatalf("attachBlackboard: %v", err)
	}
	return cp
}

func TestBlackboardWriteFailureKeepsTheOldValueUntilARetrySucceeds(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "blackboard.json")
	cp := newWorkspaceControlPlane(nil)
	if err := cp.attachBlackboard(path); err != nil {
		t.Fatal(err)
	}
	if err := cp.KVSet("root", "plan", "old"); err != nil {
		t.Fatal(err)
	}
	restore := blockDir(t, dir)
	if err := cp.KVSet("root", "plan", "new"); err == nil {
		t.Fatal("KVSet reported success although the blackboard was not written")
	}
	if v, _ := mustGet(t, cp, "root", "plan"); v != "old" {
		t.Fatalf("after a failed write the process reads %q, want the saved %q", v, "old")
	}
	restore()
	if v, _ := mustGet(t, reopen(t, path), "root", "plan"); v != "old" {
		t.Fatalf("after restart %q, want the saved old value", v)
	}
	if err := cp.KVSet("root", "plan", "new"); err != nil {
		t.Fatalf("retry after the folder is writable again: %v", err)
	}
	if v, _ := mustGet(t, reopen(t, path), "root", "plan"); v != "new" {
		t.Fatalf("after retry and restart %q, want new", v)
	}
}

func TestBlackboardFailedWriteEvictsNoBoard(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "blackboard.json")
	cp := reopen(t, path)
	for i := 0; i < maxBlackboardBoards; i++ {
		if err := cp.KVSet("root-"+string(rune('a'+i/26))+string(rune('a'+i%26)), "k", "v"); err != nil {
			t.Fatal(err)
		}
	}
	blockDir(t, dir)
	if err := cp.KVSet("root-new", "k", "v"); err == nil {
		t.Fatal("KVSet reported success although the blackboard was not written")
	}
	if _, ok := mustGet(t, cp, "root-aa", "k"); !ok {
		t.Fatal("the oldest board was evicted for a write that failed")
	}
	if _, ok := mustGet(t, cp, "root-new", "k"); ok {
		t.Fatal("the unsaved board is visible")
	}
}

func TestBlackboardUnreadableFileIsNeverOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blackboard.json")
	const broken = "{\"root\": {\"values\": {\"a\": \"1\"}" // cut short
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	cp := newWorkspaceControlPlane(nil)
	if err := cp.attachBlackboard(path); err == nil {
		t.Fatal("a file that does not parse was taken as an empty blackboard")
	}
	if err := cp.KVSet("root", "b", "2"); err == nil {
		t.Fatal("KVSet wrote over a file it could not read")
	}
	if raw, _ := os.ReadFile(path); string(raw) != broken {
		t.Fatalf("the unreadable file was changed: %q", raw)
	}
	// Once the file reads, writes go on, keeping what it held.
	if err := os.WriteFile(path, []byte(`{"root":{"values":{"a":"1"},"updatedAt":"2026-01-01T00:00:00Z"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cp.KVSet("root", "b", "2"); err != nil {
		t.Fatalf("KVSet after the file was fixed: %v", err)
	}
	again := reopen(t, path)
	if a, _ := mustGet(t, again, "root", "a"); a != "1" {
		t.Fatalf("a = %q, want the value the file held", a)
	}
	if b, _ := mustGet(t, again, "root", "b"); b != "2" {
		t.Fatalf("b = %q", b)
	}
}

func TestBlackboardReadErrorIsNotAnEmptyBoard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "blackboard.json")
	if err := os.Mkdir(path, 0o700); err != nil { // a folder where the file goes
		t.Fatal(err)
	}
	cp := newWorkspaceControlPlane(nil)
	if err := cp.attachBlackboard(path); err == nil {
		t.Fatal("a read error was taken as an empty blackboard")
	}
	if err := cp.KVSet("root", "k", "v"); err == nil {
		t.Fatal("KVSet succeeded against an unreadable blackboard")
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		t.Fatalf("the path was replaced: %v %v", info, err)
	}
}

func TestBlackboardMissingOrBlankFileIsEmpty(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.json")
	if _, ok := mustGet(t, reopen(t, missing), "root", "k"); ok {
		t.Fatal("a missing file has values")
	}
	blank := filepath.Join(dir, "blank.json")
	if err := os.WriteFile(blank, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cp := reopen(t, blank)
	if err := cp.KVSet("root", "k", "v"); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(blank); !strings.Contains(string(raw), `"k": "v"`) {
		t.Fatalf("file = %q", raw)
	}
}

func TestBlackboardWithoutAPathStaysInMemory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cp := newWorkspaceControlPlane(nil)
	if err := cp.attachBlackboard("  "); err != nil {
		t.Fatal(err)
	}
	if err := cp.KVSet("root", "k", "v"); err != nil {
		t.Fatal(err)
	}
	if v, _ := mustGet(t, cp, "root", "k"); v != "v" {
		t.Fatalf("v = %q", v)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("memory mode wrote files: %v", entries)
	}
}
