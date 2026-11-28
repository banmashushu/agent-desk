package proc

import (
	"bytes"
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
	cmd := shortLived(ctx, spec)
	out, err := cmd.Output()
	return out, finish(cmd, err)
}

// OutputLimited is Output keeping at most max bytes of stdout: a program
// that writes more is stopped there, and truncated is set. An *exec.ExitError
// it returns carries the start of stderr, as Output's does.
func OutputLimited(ctx context.Context, spec Spec, max int) (out []byte, truncated bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := shortLived(ctx, spec)
	stdout := &capped{max: max, full: cancel}
	stderr := &capped{max: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = finish(cmd, cmd.Run())
	if stdout.over {
		return stdout.buf.Bytes(), true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		exit.Stderr = stderr.buf.Bytes()
	}
	return stdout.buf.Bytes(), false, err
}

// maxStderr bounds the stderr OutputLimited keeps.
const maxStderr = 64 << 10

func shortLived(ctx context.Context, spec Spec) *exec.Cmd {
	cmd := exec.CommandContext(ctx, spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = envOrClean(spec.Env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = outputWaitDelay
	return cmd
}

// finish kills what the program left behind, and forgives a pipe that only
// a leftover child held open.
func finish(cmd *exec.Cmd, err error) error {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

// capped keeps the first max bytes written to it; past them it calls full,
// once, and takes the rest without keeping it.
type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
	full func()
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
		if len(p) <= room {
			return len(p), nil
		}
	}
	if !c.over && c.full != nil {
		c.full()
	}
	c.over = true
	return len(p), nil
}

// envOrClean is env, or the current environment cleaned of API credentials
// when env is nil, so no caller can pass them on by leaving Env out.
func envOrClean(env []string) []string {
	if env == nil {
		return CleanEnv(os.Environ())
	}
	return env
}
