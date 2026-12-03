package workflow

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// ShellRunner executes a shell command in cwd, streaming output lines to onLine
// and returning the process exit code (0 on success).
type ShellRunner func(ctx context.Context, cwd, command string, env []string, onLine func(string)) int

// DefaultShellRunner runs command cross-platform (`sh -c` on Unix, `cmd /C` on Windows).
func DefaultShellRunner(ctx context.Context, cwd, command string, env []string, onLine func(string)) int {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", command)
	}
	if cwd != "" {
		cmd.Dir = cwd
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		if onLine != nil {
			onLine("pipe error: " + err.Error())
		}
		return 1
	}
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		if onLine != nil {
			onLine("start error: " + err.Error())
		}
		return 1
	}
	_ = pw.Close()

	scanner := bufio.NewScanner(pr)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		if onLine != nil {
			onLine(scanner.Text())
		}
	}
	_ = pr.Close()

	err = cmd.Wait()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	if ctx.Err() != nil {
		return -1
	}
	if onLine != nil && !strings.Contains(err.Error(), "exit status") {
		onLine(err.Error())
	}
	return 1
}
