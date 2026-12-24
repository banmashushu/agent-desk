//go:build !windows

package cliagent

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestCLIDriverStopsProcessGroupOnNormalExit(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	script := filepath.Join(dir, "fake-orphan")
	// Spawn a background grandchild in the same process group with stdout closed
	// so the direct child exits normally while the grandchild stays alive.
	body := "#!/bin/sh\nsleep 30 >/dev/null 2>&1 &\necho $! > " + pidFile + "\necho done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	events := make(chan agent.Event, 64)
	drv := &Driver{Name: "OrphanCLI", Path: script}
	sess, err := drv.Start(context.Background(), agent.StartOptions{
		Cwd:        dir,
		Permission: agent.PermissionAuto,
		OnEvent:    func(ev agent.Event) { events <- ev },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Send(context.Background(), "run"); err != nil {
		t.Fatal(err)
	}

	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-events:
			if te, ok := ev.(agent.TurnEnded); ok {
				if te.Status != agent.StatusDone {
					t.Fatalf("status = %v (%s), want StatusDone", te.Status, te.Message)
				}
				goto check
			}
		case <-timeout:
			t.Fatal("timed out waiting for TurnEnded")
		}
	}

check:
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read grandchild pid: %v", err)
	}
	gpid, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil {
		t.Fatalf("parse grandchild pid %q: %v", string(rawPID), err)
	}
	t.Cleanup(func() { _ = syscall.Kill(gpid, syscall.SIGKILL) })

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(gpid, 0); err == syscall.ESRCH {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("grandchild pid %d survived normal turn exit", gpid)
}
