package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestWorkspaceWatchIgnore(t *testing.T) {
	ignored := []struct {
		rel   string
		isDir bool
		want  bool
	}{
		{"main.go", false, false},
		{"internal/view/root.go", false, false},
		{".git", true, false},
		{".git/HEAD", false, false},
		{".git/index", false, false},
		{".git/objects", true, true},
		{".git/refs/agent-desk", true, true},
		{"node_modules", true, true},
		{"web/node_modules", true, true},
		{"build", true, true},
		{".DS_Store", false, true},
		{"sub/.DS_Store", false, true},
	}
	for _, tc := range ignored {
		if got := workspaceWatchIgnore(tc.rel, tc.isDir); got != tc.want {
			t.Errorf("workspaceWatchIgnore(%q, %v) = %v, want %v", tc.rel, tc.isDir, got, tc.want)
		}
	}
}

func TestWorkspaceWatcherRefreshesOnFileEdit(t *testing.T) {
	dir := t.TempDir()
	hit := make(chan agent.Snapshot, 4)
	w := newWorkspaceWatcher(func(s agent.Snapshot) {
		select {
		case hit <- s:
		default:
		}
	})
	defer w.Close()

	w.Watch(agent.Snapshot{ID: "s1", Cwd: dir}, true)
	// Give FSEvents a brief moment to attach before modifying the directory.
	time.Sleep(150 * time.Millisecond)

	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package p\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-hit:
		if got.ID != "s1" {
			t.Fatalf("refreshed session = %q, want s1", got.ID)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for workspace file watcher refresh")
	}
}

func TestTrayIconPNGValid(t *testing.T) {
	data := trayIconPNG()
	if len(data) < 32 || string(data[1:4]) != "PNG" {
		t.Fatalf("expected valid PNG bytes from trayIconPNG, got %d bytes", len(data))
	}
}
