package proc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// outputWaitDelay bounds how long Output waits for a pipe that a leftover
// child keeps open after the program itself exited.
const outputWaitDelay = 500 * time.Millisecond

// Output runs a short-lived program in a process group of its own and
// returns its stdout. When ctx ends the whole group is killed; when the
// program exits, children it left behind are killed too, so none can keep
// Output, or the app, waiting on a pipe.
func Output(ctx context.Context, spec Spec) ([]byte, error) {
	cmd := exec.CommandContext(ctx, spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = envOrClean(spec.Env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = outputWaitDelay
	out, err := cmd.Output()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		// The program exited cleanly; only a leftover child held the pipe.
		err = nil
	}
	return out, err
}

// envOrClean is env, or the current environment cleaned of API credentials
// when env is nil, so no caller can pass them on by leaving Env out.
func envOrClean(env []string) []string {
	if env == nil {
		return CleanEnv(os.Environ())
	}
	return env
}
