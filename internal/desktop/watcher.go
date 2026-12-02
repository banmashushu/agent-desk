package desktop

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"agent-desk/internal/agent"
)

// workspaceWatcher watches the currently selected session's workspace directory
// with mygo.WatchFiles (native macOS FSEvents) and refreshes the Changes panel
// in real time whenever files or git metadata change.
type workspaceWatcher struct {
	refresh func(agent.Snapshot)

	mu     sync.Mutex
	dir    string
	cur    agent.Snapshot
	cancel context.CancelFunc
	closed bool
}

func newWorkspaceWatcher(refresh func(agent.Snapshot)) *workspaceWatcher {
	return &workspaceWatcher{refresh: refresh}
}

// Watch switches the watched folder to s.Cwd (or stops watching if !ok or empty).
func (w *workspaceWatcher) Watch(s agent.Snapshot, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if !ok || strings.TrimSpace(s.Cwd) == "" {
		w.stopLocked()
		return
	}
	dir := filepath.Clean(s.Cwd)
	w.cur = s
	if w.dir == dir && w.cancel != nil {
		return
	}
	w.stopLocked()
	ctx, cancel := context.WithCancel(context.Background())
	w.dir = dir
	w.cancel = cancel
	go w.run(ctx, dir)
}

// Close stops any active file watch.
func (w *workspaceWatcher) Close() {
	w.mu.Lock()
	w.closed = true
	w.stopLocked()
	w.mu.Unlock()
}

func (w *workspaceWatcher) stopLocked() {
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
	w.dir = ""
}

func (w *workspaceWatcher) run(ctx context.Context, dir string) {
	fw, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{
		Recursive: true,
		HintsOnly: true,
		Debounce:  250 * time.Millisecond,
		MaxDelay:  time.Second,
		Ignore:    workspaceWatchIgnore,
	})
	if err != nil {
		slog.Debug("workspace file watch unavailable", "dir", dir, "error", err)
		return
	}
	defer func() { _ = fw.Close() }()

	for {
		events, err := fw.Next(ctx)
		if err != nil {
			return
		}
		if len(events) == 0 {
			continue
		}
		w.mu.Lock()
		snap := w.cur
		sameDir := w.dir == dir
		w.mu.Unlock()
		if sameDir && snap.ID != "" && w.refresh != nil {
			w.refresh(snap)
		}
	}
}

func workspaceWatchIgnore(rel string, isDir bool) bool {
	if rel == "" || rel == "." {
		return false
	}
	// Avoid churn from heavy build/dependency directories and our own hidden
	// checkpoint refs, while keeping .git/HEAD & .git/index visible for branch
	// switches and commits.
	switch rel {
	case "node_modules", "build", "dist", ".next", "vendor", "target", ".venv", "__pycache__", ".idea", ".vscode":
		return true
	case ".git/objects", ".git/logs", ".git/refs/agent-desk", ".git/hooks", ".git/info":
		return true
	}
	base := rel
	if idx := strings.LastIndexByte(rel, '/'); idx >= 0 {
		base = rel[idx+1:]
	}
	if base == ".DS_Store" {
		return true
	}
	if isDir && (base == "node_modules" || base == "__pycache__" || base == ".git") {
		// Allow top-level ".git" so HEAD/index changes still trigger, but skip nested .git dirs.
		if base == ".git" && rel == ".git" {
			return false
		}
		return true
	}
	return false
}
