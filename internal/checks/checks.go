// Package checks discovers and executes non-destructive project verification
// checks (vet, lint, typecheck, test, build) and formats failure diagnostics
// into actionable agent prompts.
package checks

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/config"
)

// Status describes the lifecycle state of a project check.
type Status string

const (
	StatusIdle    Status = "idle"
	StatusRunning Status = "running"
	StatusPassed  Status = "passed"
	StatusFailed  Status = "failed"
)

const (
	// MaxOutputBytes caps captured check output per run (~32 KB), keeping the
	// tail so failure diagnostics remain intact.
	MaxOutputBytes = 32 * 1024

	// maxPromptOutputBytes bounds each check's output excerpt in FormatFixPrompt.
	maxPromptOutputBytes = 4 * 1024

	// maxManifestBytes bounds manifest files read during auto-discovery.
	maxManifestBytes = 256 * 1024

	truncPrefix = "... (output truncated)\n"
)

// Runner executes a shell command in dir and streams output lines via onLine,
// returning the process exit code.
type Runner func(ctx context.Context, dir, cmd string, extraEnv []string, onLine func(string)) int

// CheckItem describes a single runnable verification check.
type CheckItem struct {
	ID      string
	Name    string
	Command string
	Source  string // "env" or "auto"
}

// CheckResult records the outcome of running one CheckItem.
type CheckResult struct {
	Item       CheckItem
	Status     Status
	ExitCode   int
	Duration   time.Duration
	Output     string
	FinishedAt time.Time
}

// Discover returns project verification checks for cwd.
//
// Any non-empty scripts from envScripts are returned first (with Source "env").
// When envScripts yields no checks and cwd is non-empty, Discover inspects
// project marker files in cwd to propose non-destructive verification checks
// (with Source "auto").
func Discover(cwd string, envScripts []config.ProjectScript) []CheckItem {
	var out []CheckItem
	seen := map[string]bool{}

	add := func(source, name, command string) {
		cmd := strings.TrimSpace(command)
		if cmd == "" || seen[cmd] {
			return
		}
		seen[cmd] = true
		label := strings.TrimSpace(name)
		if label == "" {
			label = cmd
		}
		out = append(out, CheckItem{
			ID:      source + ":" + cmd,
			Name:    label,
			Command: cmd,
			Source:  source,
		})
	}

	for _, sc := range envScripts {
		add("env", sc.Name, sc.Command)
	}
	if len(out) > 0 || strings.TrimSpace(cwd) == "" {
		return out
	}

	hasFile := func(name string) bool {
		st, err := os.Stat(filepath.Join(cwd, name))
		return err == nil && !st.IsDir()
	}

	// Go project.
	if hasFile("go.mod") {
		add("auto", "Go Vet", "go vet ./...")
		add("auto", "Go Test", "go test ./...")
	}

	// Node / JS / TS project.
	if raw, err := os.ReadFile(filepath.Join(cwd, "package.json")); err == nil && len(raw) <= maxManifestBytes {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(raw, &pkg) == nil && len(pkg.Scripts) > 0 {
			for _, spec := range []struct {
				key  string
				name string
			}{
				{key: "typecheck", name: "Typecheck"},
				{key: "lint", name: "Lint"},
				{key: "test", name: "Test"},
				{key: "build", name: "Build"},
			} {
				if strings.TrimSpace(pkg.Scripts[spec.key]) != "" {
					add("auto", spec.name, "npm run "+spec.key)
				}
			}
		}
	}

	// Rust project.
	if hasFile("Cargo.toml") {
		add("auto", "Cargo Check", "cargo check")
		add("auto", "Cargo Test", "cargo test")
	}

	// Python project.
	if hasFile("pyproject.toml") || hasFile("pytest.ini") {
		add("auto", "Pytest", "pytest")
	}

	return out
}

// Run executes item in cwd using runner (or a default sh -c / cmd /C runner
// when runner is nil), caps captured output to ~32 KB preserving the tail, and
// returns the completed CheckResult.
func Run(ctx context.Context, cwd string, item CheckItem, extraEnv []string, runner func(ctx context.Context, dir, cmd string, extraEnv []string, onLine func(string)) int) CheckResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if runner == nil {
		runner = defaultRunner
	}

	start := time.Now()
	buf := newTailBuffer(MaxOutputBytes)
	code := runner(ctx, cwd, item.Command, extraEnv, buf.WriteLine)
	dur := time.Since(start)
	finished := time.Now()

	if ctx.Err() != nil && code == 0 {
		code = 1
	}

	status := StatusFailed
	if code == 0 && ctx.Err() == nil {
		status = StatusPassed
	}

	return CheckResult{
		Item:       item,
		Status:     status,
		ExitCode:   code,
		Duration:   dur,
		Output:     buf.String(),
		FinishedAt: finished,
	}
}

// FormatFixPrompt builds a concise, focused prompt summarizing failed checks
// so the active agent session can diagnose and fix the failures.
func FormatFixPrompt(cwd string, failed []CheckResult) string {
	if len(failed) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("The following project verification checks failed")
	if dir := strings.TrimSpace(cwd); dir != "" {
		fmt.Fprintf(&b, " in `%s`", dir)
	}
	b.WriteString(". Please inspect the errors below, fix the root cause, and re-run the checks to verify they pass.\n")

	for _, res := range failed {
		name := strings.TrimSpace(res.Item.Name)
		if name == "" {
			name = res.Item.Command
		}
		fmt.Fprintf(&b, "\n### %s (`%s`) — exit code %d\n", name, res.Item.Command, res.ExitCode)
		out := strings.TrimSpace(trimTail(res.Output, maxPromptOutputBytes))
		if out != "" {
			b.WriteString("```\n")
			b.WriteString(out)
			b.WriteString("\n```\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func defaultRunner(ctx context.Context, dir, command string, extraEnv []string, onLine func(string)) int {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	if dir != "" {
		cmd.Dir = dir
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		if onLine != nil {
			onLine(err.Error())
		}
		_ = pw.Close()
		_ = pr.Close()
		return 1
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		r := bufio.NewReaderSize(pr, 32*1024)
		for {
			line, err := r.ReadString('\n')
			if len(line) > 0 && onLine != nil {
				line = strings.TrimRight(line, "\r\n")
				onLine(line)
			}
			if err != nil {
				return
			}
		}
	}()

	err := cmd.Wait()
	_ = pw.Close()
	<-done
	_ = pr.Close()

	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

type tailBuffer struct {
	mu        sync.Mutex
	limit     int
	buf       []byte
	truncated bool
	hasLine   bool
}

func newTailBuffer(limit int) *tailBuffer {
	if limit < len(truncPrefix)+64 {
		limit = len(truncPrefix) + 64
	}
	return &tailBuffer{limit: limit}
}

func (b *tailBuffer) WriteLine(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.hasLine {
		b.buf = append(b.buf, '\n')
	}
	b.hasLine = true
	b.buf = append(b.buf, line...)

	if len(b.buf) > b.limit {
		b.truncated = true
		keep := b.limit
		b.buf = append([]byte(nil), b.buf[len(b.buf)-keep:]...)
	}
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.truncated {
		return string(b.buf)
	}
	return trimTailBytes(b.buf, b.limit)
}

func trimTail(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return trimTailBytes([]byte(s), limit)
}

func trimTailBytes(data []byte, limit int) string {
	if limit <= len(truncPrefix) {
		return string(data[max(0, len(data)-limit):])
	}
	maxTail := limit - len(truncPrefix)
	tail := data
	if len(tail) > maxTail {
		tail = tail[len(tail)-maxTail:]
	}
	// Skip leading UTF-8 continuation bytes so we never split a rune.
	for len(tail) > 0 && (tail[0]&0xC0) == 0x80 {
		tail = tail[1:]
	}
	// Advance to the next full line when doing so keeps most of the tail.
	if idx := strings.IndexByte(string(tail), '\n'); idx >= 0 && idx < len(tail)/4 {
		tail = tail[idx+1:]
	}
	return truncPrefix + string(tail)
}
