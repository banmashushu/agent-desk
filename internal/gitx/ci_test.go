package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecodeCIRunsAndTrimTail(t *testing.T) {
	raw := []byte(`[
		{"databaseId": 1001, "name": "CI", "workflowName": "Build & Test", "headBranch": "main", "headSha": "abcdef1234567890", "event": "push", "status": "completed", "conclusion": "failure", "url": "https://github.com/o/r/actions/runs/1001"},
		{"databaseId": 1002, "name": "CI", "workflowName": "Build & Test", "headBranch": "main", "headSha": "1234567890abcdef", "event": "push", "status": "completed", "conclusion": "success", "url": "https://github.com/o/r/actions/runs/1002"}
	]`)
	runs, err := decodeCIRuns(raw)
	if err != nil {
		t.Fatalf("decodeCIRuns: %v", err)
	}
	if len(runs) != 2 || !runs[0].Failed() || runs[1].Failed() {
		t.Fatalf("unexpected runs: %+v", runs)
	}
	if runs[0].ShortSHA() != "abcdef1" {
		t.Fatalf("ShortSHA = %q, want abcdef1", runs[0].ShortSHA())
	}

	big := strings.Repeat("line of log output\n", 100)
	trimmed := trimCILogTail(big, 120)
	if !strings.HasPrefix(trimmed, "… (earlier CI logs truncated)") || len(trimmed) > 200 {
		t.Fatalf("unexpected trimmed tail: %q", trimmed)
	}
}

func TestAutoDraftPRFromGitRepo(t *testing.T) {
	dir := t.TempDir()
	g := Git{Path: "git"}
	ctx := context.Background()

	run := func(args ...string) {
		t.Helper()
		if _, err := g.run(ctx, dir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Tester")
	run("config", "user.email", "tester@example.com")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "chore: initial commit")
	run("checkout", "-b", "feat/ci-fix")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "fix: resolve flaky CI test")

	title, body, err := g.AutoDraftPR(ctx, dir)
	if err != nil {
		t.Fatalf("AutoDraftPR: %v", err)
	}
	if title != "fix: resolve flaky CI test" {
		t.Fatalf("title = %q, want commit subject", title)
	}
	if !strings.Contains(body, "fix: resolve flaky CI test") || !strings.Contains(body, "a.txt") {
		t.Fatalf("body missing commit or diff stat:\n%s", body)
	}
}
