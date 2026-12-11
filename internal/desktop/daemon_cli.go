package desktop

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/app"
	"agent-desk/internal/buildinfo"
	"agent-desk/internal/daemon"
	"agent-desk/internal/quota"
	"agent-desk/internal/schedule"
)

type engineDaemonHost struct {
	desk app.Core
}

func (h engineDaemonHost) Sessions() []agent.Snapshot                       { return h.desk.Sessions() }
func (h engineDaemonHost) Providers() []agent.Provider                      { return h.desk.Providers() }
func (h engineDaemonHost) Quotas() []quota.Snapshot                         { return h.desk.Quotas() }
func (h engineDaemonHost) NewSession(req app.NewSessionRequest) (string, error) { return h.desk.NewSession(req) }
func (h engineDaemonHost) Send(id, text string) error                       { return h.desk.Send(id, text) }
func (h engineDaemonHost) Interrupt(id string) error                        { return h.desk.Interrupt(id) }
func (h engineDaemonHost) Respond(id, aid string, d agent.Decision) error   { return h.desk.Respond(id, aid, d) }
func (h engineDaemonHost) Subscribe(fn func()) func()                       { return h.desk.Subscribe(fn) }

func defaultDaemonDir() (string, error) {
	dir, err := dataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "daemon"), nil
}

func runCLIDaemon(args []string, stdout, stderr io.Writer) int {
	sub := "status"
	rest := args
	if len(args) > 0 && !isFlag(args[0]) {
		sub = args[0]
		rest = args[1:]
	}
	switch sub {
	case "start":
		return runCLIDaemonStart(rest, stdout, stderr)
	case "status":
		return runCLIDaemonStatus(rest, stdout, stderr)
	case "stop":
		return runCLIDaemonStop(rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown daemon subcommand %q (expected start, status, or stop)\n", sub)
		return 2
	}
}

func isFlag(s string) bool {
	return len(s) > 0 && s[0] == '-'
}

func runCLIDaemonStart(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon start", flag.ContinueOnError)
	fs.SetOutput(stderr)
	foreground := fs.Bool("foreground", false, "run daemon in the foreground")
	dirFlag := fs.String("dir", "", "daemon IPC directory (default <dataDir>/daemon)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	dir := *dirFlag
	if dir == "" {
		var err error
		dir, err = defaultDaemonDir()
		if err != nil {
			fmt.Fprintf(stderr, "resolve daemon dir: %v\n", err)
			return 1
		}
	}
	if !*foreground {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(stderr, "locate executable: %v\n", err)
			return 1
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		st, err := daemon.SpawnDetached(ctx, dir, exe)
		if err != nil {
			fmt.Fprintf(stderr, "start daemon failed: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "agent-desk daemon running (pid=%d, addr=%s)\n", st.PID, st.Address)
		return 0
	}

	// Foreground daemon mode: host the full agent engine + scheduled runner.
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	dataRoot, err := dataDir()
	if err != nil {
		fmt.Fprintf(stderr, "resolve data dir: %v\n", err)
		return 1
	}
	settings := openSettings(dataRoot, logger)
	eng, err := newEngine(logger, settings)
	if err != nil {
		fmt.Fprintf(stderr, "start agent engine: %v\n", err)
		return 1
	}
	eng.headless.Store(true)
	eng.setCustomAgents(openCustomAgents(dataRoot, logger))
	go eng.start()

	schedules, err := schedule.Open(filepath.Join(dataRoot, "scheduled-resumes.json"))
	if err != nil {
		schedules = schedule.NewMemoryStore()
	}
	schedRunner := schedule.NewRunner(schedules, func(e schedule.Entry) (bool, error) {
		for _, snap := range eng.desk.Sessions() {
			if snap.ID == e.SessionID && snap.AtWork() {
				return true, nil
			}
		}
		return false, eng.desk.Send(e.SessionID, e.Prompt)
	}, logger)
	schedRunner.Start(eng.ctx)
	defer schedRunner.Stop()

	srv, err := daemon.Start(dir, buildinfo.Current().Label(), engineDaemonHost{desk: eng.desk}, logger)
	if err != nil {
		eng.shutdown()
		fmt.Fprintf(stderr, "listen daemon IPC: %v\n", err)
		return 1
	}
	logger.Info("agent-desk host daemon listening", "pid", os.Getpid(), "addr", srv.Address())

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sigCh:
		logger.Info("agent-desk host daemon received signal; shutting down")
		_ = srv.Close()
	case <-srv.Done():
		logger.Info("agent-desk host daemon shutdown requested via RPC")
	}
	eng.shutdown()
	return 0
}

func runCLIDaemonStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	dirFlag := fs.String("dir", "", "daemon IPC directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	dir := *dirFlag
	if dir == "" {
		var err error
		dir, err = defaultDaemonDir()
		if err != nil {
			fmt.Fprintf(stderr, "resolve daemon dir: %v\n", err)
			return 1
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, err := daemon.NewClient(dir).Ping(ctx)
	if err != nil {
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(daemon.Status{Running: false})
			return 1
		}
		fmt.Fprintln(stdout, "agent-desk daemon: stopped")
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(st)
		return 0
	}
	fmt.Fprintf(stdout, "agent-desk daemon: running (pid=%d, version=%s, active=%d/%d, addr=%s)\n",
		st.PID, st.Version, st.ActiveSessions, st.TotalSessions, st.Address)
	return 0
}

func runCLIDaemonStop(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon stop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dirFlag := fs.String("dir", "", "daemon IPC directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	dir := *dirFlag
	if dir == "" {
		var err error
		dir, err = defaultDaemonDir()
		if err != nil {
			fmt.Fprintf(stderr, "resolve daemon dir: %v\n", err)
			return 1
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := daemon.NewClient(dir).Shutdown(ctx); err != nil {
		fmt.Fprintf(stderr, "stop daemon failed: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "agent-desk daemon stopped")
	return 0
}
