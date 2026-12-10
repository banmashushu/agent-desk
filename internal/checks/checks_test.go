package checks

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"agent-desk/internal/config"
)

func TestDiscoverEnvScriptsTakePrecedence(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/app\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	items := Discover(dir, []config.ProjectScript{
		{Name: "  ", Command: "   "},
		{Name: "Unit Tests", Command: "go test -race ./..."},
		{Name: "Duplicate", Command: "go test -race ./..."},
		{Name: "", Command: "golangci-lint run"},
	})
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2: %+v", len(items), items)
	}
	if items[0].Name != "Unit Tests" || items[0].Command != "go test -race ./..." || items[0].Source != "env" {
		t.Errorf("items[0] = %+v", items[0])
	}
	if items[1].Name != "golangci-lint run" || items[1].Command != "golangci-lint run" || items[1].Source != "env" {
		t.Errorf("items[1] = %+v", items[1])
	}
}

func TestDiscoverAutoProjectTypes(t *testing.T) {
	t.Run("go.mod", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		items := Discover(dir, nil)
		want := []struct{ name, cmd string }{
			{"Go Vet", "go vet ./..."},
			{"Go Test", "go test ./..."},
		}
		if len(items) != len(want) {
			t.Fatalf("got %+v, want %d items", items, len(want))
		}
		for i, w := range want {
			if items[i].Name != w.name || items[i].Command != w.cmd || items[i].Source != "auto" {
				t.Errorf("items[%d] = %+v, want %q / %q", i, items[i], w.name, w.cmd)
			}
		}
	})

	t.Run("package.json", func(t *testing.T) {
		dir := t.TempDir()
		pkg := `{"name":"web","scripts":{"dev":"vite","build":"vite build","test":"vitest run","lint":"eslint .","typecheck":"tsc --noEmit"}}`
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644); err != nil {
			t.Fatal(err)
		}
		items := Discover(dir, nil)
		wantCmds := []string{
			"npm run typecheck",
			"npm run lint",
			"npm run test",
			"npm run build",
		}
		if len(items) != len(wantCmds) {
			t.Fatalf("got %+v, want %v", items, wantCmds)
		}
		for i, cmd := range wantCmds {
			if items[i].Command != cmd || items[i].Source != "auto" {
				t.Errorf("items[%d] = %+v, want cmd %q", i, items[i], cmd)
			}
		}
	})

	t.Run("Cargo.toml", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "Cargo.toml"), []byte("[package]\nname = \"demo\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		items := Discover(dir, nil)
		want := []struct{ name, cmd string }{
			{"Cargo Check", "cargo check"},
			{"Cargo Test", "cargo test"},
		}
		if len(items) != len(want) {
			t.Fatalf("got %+v, want %d items", items, len(want))
		}
		for i, w := range want {
			if items[i].Name != w.name || items[i].Command != w.cmd || items[i].Source != "auto" {
				t.Errorf("items[%d] = %+v", i, items[i])
			}
		}
	})

	t.Run("pyproject.toml and pytest.ini", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\nname = \"demo\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "pytest.ini"), []byte("[pytest]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		items := Discover(dir, nil)
		if len(items) != 1 || items[0].Name != "Pytest" || items[0].Command != "pytest" || items[0].Source != "auto" {
			t.Fatalf("got %+v, want single Pytest item", items)
		}
	})

	t.Run("empty dir", func(t *testing.T) {
		if items := Discover(t.TempDir(), nil); len(items) != 0 {
			t.Fatalf("expected no checks in empty dir, got %+v", items)
		}
		if items := Discover("", nil); len(items) != 0 {
			t.Fatalf("expected no checks for empty cwd, got %+v", items)
		}
	})
}

func TestRunPassFailAndOutputCap(t *testing.T) {
	item := CheckItem{ID: "auto:go test ./...", Name: "Go Test", Command: "go test ./...", Source: "auto"}

	t.Run("pass", func(t *testing.T) {
		res := Run(context.Background(), "/repo", item, []string{"FOO=bar"}, func(ctx context.Context, dir, cmd string, extraEnv []string, onLine func(string)) int {
			if dir != "/repo" || cmd != "go test ./..." {
				t.Errorf("unexpected dir=%q cmd=%q", dir, cmd)
			}
			if len(extraEnv) != 1 || extraEnv[0] != "FOO=bar" {
				t.Errorf("unexpected extraEnv=%v", extraEnv)
			}
			onLine("ok  \tpkg/a\t0.01s")
			onLine("PASS")
			return 0
		})
		if res.Status != StatusPassed || res.ExitCode != 0 {
			t.Fatalf("res = %+v, want passed", res)
		}
		if res.Output != "ok  \tpkg/a\t0.01s\nPASS" {
			t.Errorf("output = %q", res.Output)
		}
		if res.FinishedAt.IsZero() {
			t.Error("FinishedAt should be set")
		}
	})

	t.Run("fail", func(t *testing.T) {
		res := Run(context.Background(), "/repo", item, nil, func(ctx context.Context, dir, cmd string, extraEnv []string, onLine func(string)) int {
			onLine("--- FAIL: TestLogin (0.01s)")
			onLine("    login_test.go:42: expected 200, got 500")
			return 1
		})
		if res.Status != StatusFailed || res.ExitCode != 1 {
			t.Fatalf("res = %+v, want failed with code 1", res)
		}
		if !strings.Contains(res.Output, "login_test.go:42") {
			t.Errorf("output missing failure line: %q", res.Output)
		}
	})

	t.Run("output capped keeping tail", func(t *testing.T) {
		res := Run(context.Background(), "/repo", item, nil, func(ctx context.Context, dir, cmd string, extraEnv []string, onLine func(string)) int {
			for i := 0; i < 1500; i++ {
				onLine(fmt.Sprintf("line-%04d: %s", i, strings.Repeat("x", 40)))
			}
			onLine("FINAL_FAILURE_MARKER: assertion failed in handler.go:99")
			return 2
		})
		if res.Status != StatusFailed || res.ExitCode != 2 {
			t.Fatalf("status=%v code=%d", res.Status, res.ExitCode)
		}
		if len(res.Output) > MaxOutputBytes {
			t.Fatalf("output len %d exceeds cap %d", len(res.Output), MaxOutputBytes)
		}
		if !utf8.ValidString(res.Output) {
			t.Fatal("output is not valid UTF-8")
		}
		if !strings.HasPrefix(res.Output, truncPrefix) {
			t.Errorf("expected truncation prefix, got %q", res.Output[:min(40, len(res.Output))])
		}
		if !strings.Contains(res.Output, "FINAL_FAILURE_MARKER: assertion failed in handler.go:99") {
			t.Error("tail failure marker was lost during truncation")
		}
		if strings.Contains(res.Output, "line-0000:") {
			t.Error("earliest output line should have been trimmed")
		}
	})

	t.Run("default runner", func(t *testing.T) {
		dir := t.TempDir()
		passRes := Run(context.Background(), dir, CheckItem{ID: "env:echo", Name: "Echo", Command: "echo hello-check"}, nil, nil)
		if passRes.Status != StatusPassed || passRes.ExitCode != 0 || !strings.Contains(passRes.Output, "hello-check") {
			t.Fatalf("default runner pass = %+v", passRes)
		}
		failCmd := "echo boom-err >&2; exit 3"
		if runtime.GOOS == "windows" {
			failCmd = "echo boom-err >&2 & exit /b 3"
		}
		failRes := Run(context.Background(), dir, CheckItem{ID: "env:fail", Name: "Fail", Command: failCmd}, nil, nil)
		if failRes.Status != StatusFailed || failRes.ExitCode != 3 || !strings.Contains(failRes.Output, "boom-err") {
			t.Fatalf("default runner fail = %+v", failRes)
		}
	})
}

func TestFormatFixPrompt(t *testing.T) {
	if got := FormatFixPrompt("/repo", nil); got != "" {
		t.Fatalf("expected empty prompt for no failures, got %q", got)
	}

	bigOut := strings.Repeat("noise line\n", 1000) + "REAL_ERROR: undefined symbol foo"
	prompt := FormatFixPrompt("/workspace/app", []CheckResult{
		{
			Item:     CheckItem{ID: "auto:go vet ./...", Name: "Go Vet", Command: "go vet ./..."},
			Status:   StatusFailed,
			ExitCode: 1,
			Output:   "main.go:12: unreachable code",
		},
		{
			Item:     CheckItem{ID: "auto:go test ./...", Name: "Go Test", Command: "go test ./..."},
			Status:   StatusFailed,
			ExitCode: 2,
			Output:   bigOut,
		},
	})

	for _, want := range []string{
		"/workspace/app",
		"Go Vet",
		"go vet ./...",
		"exit code 1",
		"main.go:12: unreachable code",
		"Go Test",
		"go test ./...",
		"exit code 2",
		"REAL_ERROR: undefined symbol foo",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q:\n%s", want, prompt)
		}
	}
}
