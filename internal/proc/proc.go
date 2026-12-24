// Package proc runs the coding agents' command-line programs as child
// processes: each in a process group of its own, so stopping it stops what it
// started too, with its stdio as a stream and the end of its stderr kept for
// diagnostics.
package proc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

const (
	stderrTailSize = 64 << 10
	// waitDelay bounds how long Wait waits for stderr after the process
	// exited, when a detached grandchild keeps it open.
	waitDelay = 2 * time.Second
)

// Spec describes a process to start.
type Spec struct {
	// Path is the program; Args its arguments, without the program itself.
	Path string
	Args []string
	// Dir is the working directory; the current one when empty.
	Dir string
	// Env is the whole environment of the process; when nil, the current
	// environment without API credentials (see CleanEnv).
	Env []string
}

// Process is a started child process.
type Process struct {
	cmd    *exec.Cmd
	stdio  *stdio
	stderr *ring

	done    chan struct{}
	waitErr error

	stopOnce sync.Once
}

// Start starts the process described by spec.
func Start(spec Spec) (*Process, error) {
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = envOrClean(spec.Env)
	ConfigureGroup(cmd)
	cmd.WaitDelay = waitDelay
	// Pipes of our own, not StdinPipe/StdoutPipe: Wait closes those as the
	// process exits, which can lose the last lines it wrote before exiting.
	stdinR, stdin, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("proc: stdin pipe for %s: %w", spec.Path, err)
	}
	stdout, stdoutW, err := os.Pipe()
	if err != nil {
		closeAll(stdinR, stdin)
		return nil, fmt.Errorf("proc: stdout pipe for %s: %w", spec.Path, err)
	}
	cmd.Stdin, cmd.Stdout = stdinR, stdoutW
	tail := &ring{max: stderrTailSize}
	cmd.Stderr = tail
	if err := cmd.Start(); err != nil {
		closeAll(stdinR, stdin, stdout, stdoutW)
		return nil, fmt.Errorf("proc: start %s: %w", spec.Path, err)
	}
	// The child holds its own copies of these ends now.
	closeAll(stdinR, stdoutW)
	p := &Process{
		cmd:    cmd,
		stdio:  &stdio{out: stdout, in: stdin},
		stderr: tail,
		done:   make(chan struct{}),
	}
	go p.wait()
	return p, nil
}

func (p *Process) wait() {
	p.waitErr = p.cmd.Wait()
	close(p.done)
}

// PID returns the process ID, which is also its process group ID.
func (p *Process) PID() int { return p.cmd.Process.Pid }

// Stdio returns the process's stdout to read and stdin to write. Closing it
// closes stdin, which tells most programs to finish.
func (p *Process) Stdio() io.ReadWriteCloser { return p.stdio }

// StderrTail returns the last bytes the process wrote to stderr.
func (p *Process) StderrTail() string { return p.stderr.String() }

// Done is closed once the process has exited.
func (p *Process) Done() <-chan struct{} { return p.done }

// Err returns how the process exited: nil for a zero exit status. Call it
// after Done is closed.
func (p *Process) Err() error {
	select {
	case <-p.done:
		return p.waitErr
	default:
		return nil
	}
}

// Stop closes stdin, asks the process group to terminate, and kills it if it
// is still running after grace. Even when the direct child has already exited,
// it kills the process group and closes stdout so surviving grandchildren
// cannot leak as orphan processes or keep stdout readers blocked. It bounds
// the post-SIGKILL wait so a detached grandchild holding a descriptor can
// never stall app shutdown indefinitely.
func (p *Process) Stop(grace time.Duration) {
	p.stopOnce.Do(func() {
		_ = p.stdio.Close()
		defer p.stdio.closeOut()
		select {
		case <-p.done:
			killProcessGroup(p.cmd.Process)
			return
		default:
		}
		terminateGroup(p.cmd.Process)
		select {
		case <-p.done:
		case <-time.After(grace):
		}
		killProcessGroup(p.cmd.Process)
	})
	select {
	case <-p.done:
	case <-time.After(500 * time.Millisecond):
	}
}

func closeAll(files ...*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

// stdio joins the child's stdout and stdin into one stream. Reading to the
// end releases stdout; closing releases stdin (keeping stdout readable for
// callers that close stdin before draining output, while Process.Stop closes
// stdout as well to unblock readers on teardown).
type stdio struct {
	out *os.File
	in  *os.File

	inOnce  sync.Once
	inErr   error
	outOnce sync.Once
	outErr  error
}

func (s *stdio) Read(b []byte) (int, error) {
	n, err := s.out.Read(b)
	if errors.Is(err, io.EOF) {
		_ = s.closeOut()
	}
	return n, err
}

func (s *stdio) Write(b []byte) (int, error) { return s.in.Write(b) }

func (s *stdio) Close() error {
	s.inOnce.Do(func() {
		s.inErr = s.in.Close()
	})
	return s.inErr
}

func (s *stdio) closeOut() error {
	s.outOnce.Do(func() {
		s.outErr = s.out.Close()
	})
	return s.outErr
}

// ring keeps the last max bytes written to it.
type ring struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (r *ring) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, b...)
	if over := len(r.buf) - r.max; over > 0 {
		r.buf = append(r.buf[:0:0], r.buf[over:]...)
	}
	return len(b), nil
}

func (r *ring) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.buf)
}
