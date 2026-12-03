package cliagent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestBuildCommandArgs(t *testing.T) {
	got := buildCommandArgs([]string{"--prompt"}, "hello world")
	if len(got) != 2 || got[0] != "--prompt" || got[1] != "hello world" {
		t.Fatalf("got %q", got)
	}
	got2 := buildCommandArgs([]string{"run", "--msg={prompt}", "--quiet"}, "fix bug")
	if len(got2) != 3 || got2[1] != "--msg=fix bug" {
		t.Fatalf("got %q", got2)
	}
}

func TestCLIDriverStreamsTurnsAndMaintainsHistory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses /bin/sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-zcode")
	body := "#!/bin/sh\necho \"line1: $*\"\necho \"line2: ok\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	events := make(chan agent.Event, 64)
	drv := &Driver{Name: "ZCode", Path: script, Args: []string{"--prompt"}}
	sess, err := drv.Start(context.Background(), agent.StartOptions{
		Cwd:     dir,
		OnEvent: func(ev agent.Event) { events <- ev },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Send(context.Background(), "hello zcode"); err != nil {
		t.Fatal(err)
	}

	waitTurn := func() (string, agent.Status) {
		var deltas strings.Builder
		timeout := time.After(5 * time.Second)
		for {
			select {
			case ev := <-events:
				switch e := ev.(type) {
				case agent.ItemDelta:
					deltas.WriteString(e.Delta)
				case agent.TurnEnded:
					return deltas.String(), e.Status
				}
			case <-timeout:
				t.Fatal("timed out waiting for cliagent turn")
			}
		}
	}

	out1, st1 := waitTurn()
	if st1 != agent.StatusDone {
		t.Fatalf("status = %v, want StatusDone", st1)
	}
	if !strings.Contains(out1, "--prompt hello zcode") || !strings.Contains(out1, "line2: ok") {
		t.Fatalf("unexpected streamed output: %q", out1)
	}

	// Second turn should carry prior conversation context automatically.
	if err := sess.Send(context.Background(), "follow up"); err != nil {
		t.Fatal(err)
	}
	out2, st2 := waitTurn()
	if st2 != agent.StatusDone {
		t.Fatalf("second status = %v, want StatusDone", st2)
	}
	if !strings.Contains(out2, "Previous conversation context:") || !strings.Contains(out2, "follow up") {
		t.Fatalf("expected multi-turn context in second turn, got %q", out2)
	}
}
