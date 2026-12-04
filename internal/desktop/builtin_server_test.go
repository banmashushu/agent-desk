package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
	"agent-desk/internal/session"
	"agent-desk/internal/store"
)

func TestBuiltInServerHonorsDisableAndRecoversAfterExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the synthetic stdio server is a POSIX shell script")
	}
	for _, provider := range []agent.Provider{agent.Codex, agent.Antigravity} {
		t.Run(string(provider), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			logFile := filepath.Join(dir, "launches")
			bin := filepath.Join(dir, "fixture-server")
			const script = `#!/bin/sh
echo started >> "$LAUNCH_LOG"
IFS= read -r init || exit 1
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
while IFS= read -r req; do :; done
`
			if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			settings, err := config.OpenCustomAgents(filepath.Join(dir, "agents.json"))
			if err != nil {
				t.Fatal(err)
			}
			sessions, err := store.OpenSessions(filepath.Join(dir, "sessions"))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			e := &engine{
				ctx: ctx, logger: quiet, env: []string{"LAUNCH_LOG=" + logFile}, customAgents: settings,
				codexPath: bin, agyPath: bin, lazy: newLazyCodex(), lazyAgy: newLazyAntigravity(),
				quotas:   quota.NewService(quota.Options{Logger: quiet}),
				sessions: session.NewManager(session.Options{Store: sessions, Logger: quiet}),
			}
			e.desk = app.NewDesk(e.sessions, nil)
			start := e.startCodex
			if provider == agent.Antigravity {
				start = e.startAntigravity
			}
			current := func() interface{ Stop() } {
				e.mu.Lock()
				defer e.mu.Unlock()
				if provider == agent.Codex && e.server != nil {
					return e.server
				}
				if provider == agent.Antigravity && e.agyServer != nil {
					return e.agyServer
				}
				return nil
			}
			t.Cleanup(func() {
				cancel()
				if srv := current(); srv != nil {
					srv.Stop()
				}
				e.sessions.Close()
			})

			if err := settings.SetEnabled(provider, false); err != nil {
				t.Fatal(err)
			}
			start()
			if _, err := os.Stat(logFile); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("disabled server launched: stat = %v", err)
			}
			if err := settings.SetEnabled(provider, true); err != nil {
				t.Fatal(err)
			}
			var starts sync.WaitGroup
			for range 4 {
				starts.Add(1)
				go func() {
					defer starts.Done()
					start()
				}()
			}
			starts.Wait()
			first := current()
			if first == nil {
				t.Fatal("enabled server did not start")
			}
			if calls, err := os.ReadFile(logFile); err != nil || string(calls) != "started\n" {
				t.Fatalf("concurrent starts launched %q, err=%v", calls, err)
			}
			first.Stop()
			timeout := time.NewTimer(8 * time.Second)
			defer timeout.Stop()
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-timeout.C:
					t.Fatal("server did not reconnect after the first process exited")
				case <-tick.C:
					if next := current(); next != nil && next != first {
						return
					}
				}
			}
		})
	}
}
