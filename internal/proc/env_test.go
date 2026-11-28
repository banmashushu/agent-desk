package proc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCleanEnvDropsCredentialVariables(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"ANTHROPIC_API_KEY=sk-ant-x",
		"ANTHROPIC_AUTH_TOKEN=tok",
		"OPENAI_API_KEY=sk-x",
		"OPENAI_BASE_URL=https://example.com",
		"HOME=/Users/u",
		"ANTHROPIC_MODEL=opus",
		"ANTHROPIC_BASE_URL=https://gateway.example.com",
		"CODEX_API_KEY=x",
		"CLAUDE_CODE_USE_BEDROCK=1",
		"CLAUDE_CODE_USE_VERTEX=1",
	}
	got := CleanEnv(in)
	want := []string{"PATH=/usr/bin", "HOME=/Users/u", "ANTHROPIC_MODEL=opus"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if len(in) != 11 {
		t.Fatal("CleanEnv changed its input")
	}
}

func TestWithPathReplacesOrAdds(t *testing.T) {
	got := WithPath([]string{"HOME=/h", "PATH=/old"}, "/new")
	if !slices.Equal(got, []string{"HOME=/h", "PATH=/new"}) {
		t.Fatalf("got %q", got)
	}
	got = WithPath([]string{"HOME=/h"}, "/new")
	if !slices.Equal(got, []string{"HOME=/h", "PATH=/new"}) {
		t.Fatalf("got %q", got)
	}
}

func TestLookPathSearchesTheGivenPath(t *testing.T) {
	dir := t.TempDir()
	tool := filepath.Join(dir, "fake-tool")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	notExec := filepath.Join(dir, "plain")
	if err := os.WriteFile(notExec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := "/nonexistent-dir:" + dir

	got, err := LookPath("fake-tool", path)
	if err != nil || got != tool {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := LookPath("plain", path); err == nil {
		t.Fatal("found a file that is not executable")
	}
	if got, err := LookPath(tool, ""); err != nil || got != tool {
		t.Fatalf("absolute path: %q, %v", got, err)
	}
}

func TestLoginPathReadsPastShellNoise(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "fake-shell")
	script := "#!/bin/sh\necho 'welcome banner'\nPATH=/login/bin:/usr/bin\nexport PATH\neval \"$2\"\necho 'goodbye'\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	got, err := LoginPath(ctx, shell)

	if err != nil || got != "/login/bin:/usr/bin" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestLoginPathFailsWithoutMarker(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "silent-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\necho nothing useful\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoginPath(context.Background(), shell); err == nil {
		t.Fatal("want an error")
	}
}

func TestFallbackPathKeepsCurrentAndAddsCommonDirs(t *testing.T) {
	got := FallbackPath("/usr/bin")
	for _, dir := range []string{"/usr/bin", "/opt/homebrew/bin", "/usr/local/bin"} {
		if !slices.Contains(strings.Split(got, ":"), dir) {
			t.Errorf("%q missing from %q", dir, got)
		}
	}
}

func TestOutputReturnsWhenABackgroundJobKeepsStdout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	out, err := Output(ctx, Spec{Path: "/bin/sh", Args: []string{"-c", "sleep 30 & echo hi"}})
	if took := time.Since(start); took > 4*time.Second {
		t.Fatalf("Output took %v: it waited for the background job", took)
	}
	if err != nil || strings.TrimSpace(string(out)) != "hi" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestOutputKillsTheGroupOnTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Output(ctx, Spec{Path: "/bin/sh", Args: []string{"-c", "sleep 30"}}); err == nil {
		t.Fatal("want an error after the timeout")
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Fatalf("Output took %v after its timeout", took)
	}
}

func TestLoginPathHonorsItsTimeout(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "slow-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nsleep 30 &\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := LoginPath(ctx, shell); err == nil {
		t.Fatal("want an error")
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Fatalf("LoginPath took %v", took)
	}
}

func TestOutputLimitedStopsAProgramThatWritesTooMuch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	out, truncated, err := OutputLimited(ctx, Spec{Path: "/usr/bin/yes"}, 1000)
	if err != nil || !truncated || len(out) != 1000 {
		t.Fatalf("out = %d bytes, truncated %v, err %v", len(out), truncated, err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Fatalf("took %v", took)
	}
	out, truncated, err = OutputLimited(ctx, Spec{Path: "/bin/echo", Args: []string{"hi"}}, 1000)
	if err != nil || truncated || string(out) != "hi\n" {
		t.Fatalf("small output = %q %v %v", out, truncated, err)
	}
	_, _, err = OutputLimited(ctx, Spec{Path: "/bin/sh", Args: []string{"-c", "echo oops >&2; exit 3"}}, 1000)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || strings.TrimSpace(string(exit.Stderr)) != "oops" {
		t.Fatalf("err = %v", err)
	}
}
