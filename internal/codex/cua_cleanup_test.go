package codex

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestParseSkyNotifyFromConfig(t *testing.T) {
	dir := t.TempDir()

	// 1. Valid top-level SkyComputerUseClient notify hook with trailing comment.
	cfgPath := filepath.Join(dir, "config.toml")
	cfg := `model = "gpt-6.3-astra"
notify = ["/Users/test/.codex/computer-use/Codex Computer Use.app/Contents/SharedSupport/SkyComputerUseClient.app/Contents/MacOS/SkyComputerUseClient", "turn-ended"] # comment

[mcp_servers.node_repl]
command = "/Applications/ChatGPT.app/Contents/Resources/cua_node/bin/node_repl"
`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	got := parseSkyNotifyFromConfig(cfgPath)
	want := []string{
		"/Users/test/.codex/computer-use/Codex Computer Use.app/Contents/SharedSupport/SkyComputerUseClient.app/Contents/MacOS/SkyComputerUseClient",
		"turn-ended",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parseSkyNotifyFromConfig = %v, want %v", got, want)
	}

	// 2. Non-SkyComputerUseClient notify hook must be ignored for safety.
	otherPath := filepath.Join(dir, "other.toml")
	if err := os.WriteFile(otherPath, []byte(`notify = ["/bin/sh", "-c", "echo hi"]`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := parseSkyNotifyFromConfig(otherPath); got != nil {
		t.Fatalf("expected non-Sky notify hook to be ignored, got %v", got)
	}

	// 3. Nested table `notify` must not be misread as top-level Codex notify.
	nestedPath := filepath.Join(dir, "nested.toml")
	nested := "[other]\nnotify = [\"/tmp/SkyComputerUseClient\", \"turn-ended\"]\n"
	if err := os.WriteFile(nestedPath, []byte(nested), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := parseSkyNotifyFromConfig(nestedPath); got != nil {
		t.Fatalf("expected nested table notify to be ignored, got %v", got)
	}
}

func TestSelectHelperDescendantsOnlyTargetsOwnedServerTree(t *testing.T) {
	all := []helperProc{
		{pid: 85394, ppid: 85363, pgid: 85394, cmd: "/opt/homebrew/bin/codex app-server"},
		{pid: 85822, ppid: 85394, pgid: 85822, cmd: "/Applications/ChatGPT.app/Contents/Resources/cua_node/bin/node_repl --require-browser-access"},
		{pid: 85823, ppid: 85394, pgid: 85823, cmd: "/Applications/ChatGPT.app/Contents/Resources/cua_node/bin/node_repl"},
		{pid: 86279, ppid: 85394, pgid: 86279, cmd: "/opt/homebrew/Caskroom/codex/bin/codex-code-mode-host --listen grpc+stdio://"},
		{pid: 86299, ppid: 85823, pgid: 86299, cmd: "/Users/x/.codex/computer-use/Codex Computer Use.app/Contents/SharedSupport/SkyComputerUseClient.app/Contents/MacOS/SkyComputerUseClient mcp"},
		// Unrelated child of our server (must NOT be killed as a helper).
		{pid: 86300, ppid: 85394, pgid: 86300, cmd: "/usr/bin/git status"},
		// ChatGPT.app's own codex app-server and node_repl (must NEVER be selected).
		{pid: 70776, ppid: 70742, pgid: 70712, cmd: "/Applications/ChatGPT.app/Contents/Resources/codex-cli/codex app-server"},
		{pid: 71396, ppid: 70776, pgid: 71396, cmd: "/Applications/ChatGPT.app/Contents/Resources/cua_node/bin/node_repl"},
	}

	got := selectHelperDescendants(all, 85394)
	var pids []int
	for _, p := range got {
		pids = append(pids, p.pid)
	}
	slices.Sort(pids)
	want := []int{85822, 85823, 86279, 86299}
	if !slices.Equal(pids, want) {
		t.Fatalf("selected helper pids = %v, want %v", pids, want)
	}
}

func TestTurnEndedHooksOnInterruptedFailedAndMidTurnClose(t *testing.T) {
	type call struct {
		threadID string
		turnID   string
		status   agent.Status
	}
	var mu sync.Mutex
	var calls []call
	idleCount := 0

	client, srv := newClientPair(t, Options{
		onTurnEnded: func(threadID, turnID string, status agent.Status) {
			mu.Lock()
			calls = append(calls, call{threadID: threadID, turnID: turnID, status: status})
			mu.Unlock()
		},
		onThreadsIdle: func() {
			mu.Lock()
			idleCount++
			mu.Unlock()
		},
	})
	drv := NewDriver(func(context.Context) (*Client, error) { return client, nil })

	// Open thread 1.
	go func() {
		req := srv.expect("thread/start")
		srv.reply(req, `{"thread":{"id":"th-1"},"model":"m","cwd":"/tmp"}`)
	}()
	s1, err := drv.Start(testCtx(t), agent.StartOptions{Cwd: "/tmp", OnEvent: func(agent.Event) {}})
	if err != nil {
		t.Fatalf("Start th-1: %v", err)
	}

	// 1. Interrupted turn fires onTurnEnded.
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"turn-int"}}`)
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"turn-int","status":"interrupted"}}`)

	// 2. Failed turn fires onTurnEnded.
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"turn-fail"}}`)
	srv.notify("turn/completed", `{"threadId":"th-1","turn":{"id":"turn-fail","status":"failed","error":{"message":"boom"}}}`)

	// 3. Closing thread mid-turn fires onTurnEnded AND onThreadsIdle (since it was the last thread).
	srv.notify("turn/started", `{"threadId":"th-1","turn":{"id":"turn-close"}}`)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(client.activeTurns()) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := s1.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(calls)
		idle := idleCount
		mu.Unlock()
		if n == 3 && idle == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 3 {
		t.Fatalf("turn-ended calls = %+v, want 3", calls)
	}
	if calls[0] != (call{"th-1", "turn-int", agent.StatusInterrupted}) {
		t.Errorf("calls[0] = %+v", calls[0])
	}
	if calls[1] != (call{"th-1", "turn-fail", agent.StatusFailed}) {
		t.Errorf("calls[1] = %+v", calls[1])
	}
	if calls[2] != (call{"th-1", "turn-close", agent.StatusInterrupted}) {
		t.Errorf("calls[2] = %+v", calls[2])
	}
	if idleCount != 1 {
		t.Errorf("idleCount = %d, want 1", idleCount)
	}
}

func TestServerNotifyDedupeAndExitCleanup(t *testing.T) {
	var mu sync.Mutex
	var notified []string
	var killed []int
	cuaRunning := false

	s := &Server{
		serverPID:    85394,
		notifyCmd:    []string{"/fake/SkyComputerUseClient", "turn-ended"},
		isCUARunning: func() bool { return cuaRunning },
		runNotify: func(_ context.Context, _ []string, threadID, turnID string, _ []string, _ *slog.Logger) {
			mu.Lock()
			notified = append(notified, threadID+":"+turnID)
			mu.Unlock()
		},
		findHelpers: func(pid int) []helperProc {
			if pid != 85394 {
				return nil
			}
			return []helperProc{
				{pid: 19501, ppid: 85394, pgid: 19501, cmd: "/Applications/ChatGPT.app/Contents/Resources/cua_node/bin/node_repl"},
			}
		},
		killHelpers: func(_ int, candidates []helperProc, _ time.Duration, _ *slog.Logger) {
			mu.Lock()
			for _, c := range candidates {
				killed = append(killed, c.pid)
			}
			mu.Unlock()
		},
		trackedHelpers: map[int]helperProc{},
		notifiedTurns:  map[string]struct{}{},
		exitHelpers:    map[int]helperProc{},
	}

	// When Codex Computer Use.app is not running, notifyTurnEndedOnce must be a no-op.
	s.notifyTurnEndedOnce(context.Background(), "th-1", "turn-0")
	if len(notified) != 0 {
		t.Fatalf("notified when CUA not running: %v", notified)
	}

	// Once running, notify fires once per (thread, turn) and deduplicates repeats.
	cuaRunning = true
	s.notifyTurnEndedOnce(context.Background(), "th-1", "turn-1")
	s.notifyTurnEndedOnce(context.Background(), "th-1", "turn-1")
	if !slices.Equal(notified, []string{"th-1:turn-1"}) {
		t.Fatalf("notified = %v, want [th-1:turn-1]", notified)
	}

	// Stage exit cleanup with an active turn and tracked helper; cleanupAfterExit runs once.
	s.mu.Lock()
	s.exitActive = []activeTurn{{threadID: "th-1", turnID: "turn-2"}}
	s.mu.Unlock()
	s.stageExitCleanup()
	s.cleanupAfterExit()
	s.cleanupAfterExit()

	if !slices.Equal(notified, []string{"th-1:turn-1", "th-1:turn-2"}) {
		t.Fatalf("notified after exit = %v, want [th-1:turn-1 th-1:turn-2]", notified)
	}
	if !slices.Equal(killed, []int{19501}) {
		t.Fatalf("killed helpers = %v, want [19501]", killed)
	}
}

func TestRecordHelpersPrunesDeadPIDs(t *testing.T) {
	var snapshot []helperProc
	s := &Server{
		serverPID:      85394,
		findHelpers:    func(int) []helperProc { return snapshot },
		trackedHelpers: map[int]helperProc{},
	}

	snapshot = []helperProc{{pid: 101}, {pid: 102}}
	s.recordHelpers()
	if len(s.trackedHelpers) != 2 {
		t.Fatalf("trackedHelpers = %v, want 2 entries", s.trackedHelpers)
	}

	// PID 101 exits, PID 103 spawns -> PID 101 must be pruned.
	snapshot = []helperProc{{pid: 102}, {pid: 103}}
	s.recordHelpers()
	if _, ok := s.trackedHelpers[101]; ok {
		t.Fatalf("dead PID 101 was not pruned: %v", s.trackedHelpers)
	}
	if len(s.trackedHelpers) != 2 || s.trackedHelpers[102].pid != 102 || s.trackedHelpers[103].pid != 103 {
		t.Fatalf("trackedHelpers = %v, want {102, 103}", s.trackedHelpers)
	}

	// All helpers exit while server is running -> trackedHelpers becomes empty.
	snapshot = nil
	s.recordHelpers()
	if len(s.trackedHelpers) != 0 {
		t.Fatalf("expected trackedHelpers empty when no live helpers remain, got %v", s.trackedHelpers)
	}
}
