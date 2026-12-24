//go:build !windows

package proc

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain lets the test binary act as the child process: with
// PROC_TEST_MODE set, it runs that mode instead of the tests.
func TestMain(m *testing.M) {
	if mode := os.Getenv("PROC_TEST_MODE"); mode != "" {
		helper(mode)
		return
	}
	os.Exit(m.Run())
}

func helper(mode string) {
	switch mode {
	case "echo":
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			fmt.Println("echo:" + sc.Text())
		}
		os.Exit(0)
	case "stderr":
		for i := 0; i < 2000; i++ {
			fmt.Fprintf(os.Stderr, "line %04d\n", i)
		}
		os.Exit(3)
	case "stubborn":
		signal.Ignore(syscall.SIGTERM)
		fmt.Println("ready")
		time.Sleep(time.Minute)
		os.Exit(0)
	case "env":
		for _, kv := range os.Environ() {
			fmt.Println(kv)
		}
		os.Exit(0)
	case "grandchild":
		// A detached grandchild that keeps our stderr open after we exit.
		cmd := exec.Command("sleep", "30")
		cmd.Stderr = os.Stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			os.Exit(4)
		}
		fmt.Printf("ready %d\n", cmd.Process.Pid)
		time.Sleep(time.Minute)
		os.Exit(0)
	case "orphan_grandchild":
		// A same-process-group grandchild that ignores SIGTERM and holds stdout
		// open after the direct child exits immediately.
		cmd := exec.Command("/bin/sh", "-c", `trap "" TERM; sleep 30`)
		cmd.Stdout = os.Stdout
		if err := cmd.Start(); err != nil {
			os.Exit(4)
		}
		fmt.Printf("ready %d\n", cmd.Process.Pid)
		os.Exit(0)
	case "grace_grandchild":
		// Direct child exits promptly on SIGTERM, while a same-group grandchild
		// ignores SIGTERM and stays alive unless Stop kills the process group.
		cmd := exec.Command("/bin/sh", "-c", `trap "" TERM; sleep 30`)
		cmd.Stdout = os.Stdout
		if err := cmd.Start(); err != nil {
			os.Exit(4)
		}
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGTERM)
		fmt.Printf("ready %d\n", cmd.Process.Pid)
		<-ch
		os.Exit(0)
	}
	os.Exit(2)
}

func helperSpec(mode string, extraEnv ...string) Spec {
	exe, _ := os.Executable()
	env := append(os.Environ(), "PROC_TEST_MODE="+mode)
	return Spec{Path: exe, Env: append(env, extraEnv...)}
}

func TestStdioRoundTrip(t *testing.T) {
	p, err := Start(helperSpec("echo"))
	if err != nil {
		t.Fatal(err)
	}
	rw := p.Stdio()
	if _, err := io.WriteString(rw, "hello\n"); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(rw).ReadString('\n')
	if err != nil || line != "echo:hello\n" {
		t.Fatalf("line = %q, err = %v", line, err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}
	waitDone(t, p)
	if p.Err() != nil {
		t.Fatalf("exit err = %v", p.Err())
	}
}

func TestOwnProcessGroup(t *testing.T) {
	p, err := Start(helperSpec("stubborn"))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop(100 * time.Millisecond)
	pgid, err := syscall.Getpgid(p.PID())
	if err != nil {
		t.Fatal(err)
	}
	if pgid != p.PID() {
		t.Fatalf("pgid = %d, want the child's own pid %d", pgid, p.PID())
	}
}

func TestStderrTailKeepsTheEnd(t *testing.T) {
	p, err := Start(helperSpec("stderr"))
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, p)
	tail := p.StderrTail()
	if !strings.HasSuffix(tail, "line 1999\n") {
		t.Fatalf("tail ends with %q", tail[max(0, len(tail)-20):])
	}
	if len(tail) > stderrTailSize {
		t.Fatalf("tail is %d bytes, over the %d limit", len(tail), stderrTailSize)
	}
	if p.Err() == nil {
		t.Fatal("want a non-zero exit error")
	}
}

func TestStopEscalatesToKill(t *testing.T) {
	p, err := Start(helperSpec("stubborn"))
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(p.Stdio()).ReadString('\n')
	if err != nil || line != "ready\n" {
		t.Fatalf("line = %q, err = %v", line, err)
	}
	start := time.Now()
	p.Stop(200 * time.Millisecond)
	waitDone(t, p)
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("stop took %v", took)
	}
	p.Stop(time.Millisecond) // stopping twice is harmless
}

func TestStartFailsForMissingBinary(t *testing.T) {
	if _, err := Start(Spec{Path: "/nonexistent/agent-desk-binary"}); err == nil {
		t.Fatal("want an error")
	}
}

func TestEnvReachesTheChild(t *testing.T) {
	p, err := Start(helperSpec("env", "AGENT_DESK_MARK=1"))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(p.Stdio())
	waitDone(t, p)
	if !strings.Contains(string(out), "AGENT_DESK_MARK=1") {
		t.Fatal("environment not passed to the child")
	}
}

func waitDone(t *testing.T, p *Process) {
	t.Helper()
	select {
	case <-p.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("process did not exit")
	}
}

func TestStopDoesNotWaitForAGrandchildHoldingStderr(t *testing.T) {
	p, err := Start(helperSpec("grandchild"))
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(p.Stdio()).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "ready ") {
		t.Fatalf("line = %q, err = %v", line, err)
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "ready "))); err == nil {
		t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	}
	start := time.Now()
	p.Stop(200 * time.Millisecond)
	if took := time.Since(start); took > 4*time.Second {
		t.Fatalf("Stop took %v: it waited for the grandchild", took)
	}
}

func TestStartWithoutEnvCleansTheInheritedOne(t *testing.T) {
	t.Setenv("PROC_TEST_MODE", "env")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-should-not-pass")
	exe, _ := os.Executable()
	p, err := Start(Spec{Path: exe})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(p.Stdio())
	waitDone(t, p)
	if strings.Contains(string(out), "sk-ant-should-not-pass") {
		t.Fatal("an API key reached the child")
	}
	if !strings.Contains(string(out), "PROC_TEST_MODE=env") {
		t.Fatal("the rest of the environment was not passed")
	}
}

func waitPIDDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("grandchild pid %d is still alive after Stop", pid)
}

func TestStopAfterChildExitKillsGrandchildAndUnblocksStdout(t *testing.T) {
	p, err := Start(helperSpec("orphan_grandchild"))
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(p.Stdio())
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "ready ") {
		t.Fatalf("line = %q, err = %v", line, err)
	}
	gpid, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "ready ")))
	if err != nil {
		t.Fatalf("bad pid %q: %v", line, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(gpid, syscall.SIGKILL) })

	// Direct child exits immediately while grandchild stays alive holding stdout.
	waitDone(t, p)
	if err := syscall.Kill(gpid, 0); err != nil {
		t.Fatalf("expected grandchild %d to still be alive after child exit, got %v", gpid, err)
	}

	readDone := make(chan error, 1)
	go func() {
		_, rerr := br.ReadByte()
		readDone <- rerr
	}()

	p.Stop(200 * time.Millisecond)

	select {
	case <-readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("stdout reader remained blocked after Stop")
	}
	waitPIDDead(t, gpid)
}

func TestStopDuringGraceKillsSurvivingGrandchild(t *testing.T) {
	p, err := Start(helperSpec("grace_grandchild"))
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(p.Stdio())
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "ready ") {
		t.Fatalf("line = %q, err = %v", line, err)
	}
	gpid, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "ready ")))
	if err != nil {
		t.Fatalf("bad pid %q: %v", line, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(gpid, syscall.SIGKILL) })

	// Direct child exits quickly on SIGTERM during grace; grandchild ignores SIGTERM
	// and must still be killed by Stop.
	p.Stop(500 * time.Millisecond)
	waitDone(t, p)
	waitPIDDead(t, gpid)
}
