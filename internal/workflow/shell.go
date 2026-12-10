package workflow

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"agent-desk/internal/proc"
)

const shellWaitDelay = 500 * time.Millisecond

// ShellRunner executes a shell command in cwd, streaming output lines to onLine
// and returning the process exit code (0 on success).
type ShellRunner func(ctx context.Context, cwd, command string, env []string, onLine func(string)) int

// DefaultShellRunner runs command cross-platform (`sh -c` on Unix, `cmd /C` on Windows)
// inside its own process group so context cancellation and command exit always
// terminate grandchild processes without hanging pipe reads.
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
	proc.ConfigureContextGroup(cmd)
	cmd.WaitDelay = shellWaitDelay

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
		if ctx.Err() != nil {
			return -1
		}
		if onLine != nil {
			onLine("start error: " + err.Error())
		}
		return 1
	}
	_ = pw.Close()

	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			if onLine != nil {
				onLine(scanner.Text())
			}
		}
		if scanner.Err() != nil {
			_, _ = io.Copy(io.Discard, pr)
		}
	}()

	err = cmd.Wait()
	// Terminate any surviving background grandchildren in the process group so
	// they cannot leak or keep the stdout/stderr pipe open.
	proc.KillGroup(cmd)

	select {
	case <-scanDone:
	case <-time.After(shellWaitDelay):
		_ = pr.Close()
		<-scanDone
	}
	_ = pr.Close()

	if errors.Is(err, exec.ErrWaitDelay) {
		if ctx.Err() != nil {
			return -1
		}
		return 0
	}
	if err == nil {
		return 0
	}
	if ctx.Err() != nil {
		return -1
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	if onLine != nil && !strings.Contains(err.Error(), "exit status") {
		onLine(err.Error())
	}
	return 1
}
