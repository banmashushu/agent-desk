package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

// fakeCLI writes an executable that prints name, standing in for an agent's
// CLI so a test can see which one a predictor ran.
func fakeCLI(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPromptPredictorsStayWithTheirOwnProvider(t *testing.T) {
	tools := config.Tools{
		Claude:      fakeCLI(t, "claude", "echo claude"),
		Codex:       fakeCLI(t, "codex", "echo codex"),
		Antigravity: fakeCLI(t, "agy", "echo agy"),
	}
	preds := newPromptPredictors(tools, nil)
	for p, want := range map[agent.Provider]string{
		agent.Claude:      "claude",
		agent.Codex:       "codex",
		agent.Antigravity: "agy",
	} {
		predict, ok := preds[p]
		if !ok {
			t.Fatalf("no predictor for %s", p)
		}
		out, err := predict(context.Background(), "predict", nil)
		if err != nil {
			t.Fatalf("%s predictor: %v", p, err)
		}
		if got := strings.TrimSpace(out); got != want {
			t.Fatalf("%s predictor ran %q's CLI", p, got)
		}
	}
}

func TestPromptPredictorsNeverFallBackToAnotherProvider(t *testing.T) {
	onlyAgy := config.Tools{Antigravity: fakeCLI(t, "agy", "echo agy")}
	preds := newPromptPredictors(onlyAgy, nil)
	if len(preds) != 1 || preds[agent.Antigravity] == nil {
		t.Fatalf("predictors = %v, want only antigravity", preds)
	}
	if got := newPromptPredictors(config.Tools{Codex: fakeCLI(t, "codex", "echo codex")}, nil); len(got) != 1 || got[agent.Codex] == nil {
		t.Fatalf("predictors with only Codex = %v, want only codex", got)
	}
	if got := newPromptPredictors(config.Tools{}, nil); len(got) != 0 {
		t.Fatalf("predictors with no tools = %v, want none", got)
	}
}

func TestPromptPredictorReportsAFailingCLI(t *testing.T) {
	preds := newPromptPredictors(config.Tools{Claude: fakeCLI(t, "claude", "exit 3")}, nil)
	if _, err := preds[agent.Claude](context.Background(), "predict", nil); err == nil {
		t.Fatal("want an error from a CLI that exits 3")
	}
}

func TestClaudePredictorRunsWithoutToolsOrSessions(t *testing.T) {
	spec, ok := predictorSpec(agent.Claude, config.Tools{Claude: " /bin/claude "})
	if !ok || spec.Path != "/bin/claude" {
		t.Fatalf("spec = %+v, %v", spec, ok)
	}
	args := strings.Join(spec.Args, " ")
	for _, want := range []string{"--no-session-persistence", "--tools ", "--model haiku"} {
		if !strings.Contains(args, want) {
			t.Fatalf("claude predictor args %q lack %q", args, want)
		}
	}
	codexSpec, ok := predictorSpec(agent.Codex, config.Tools{Codex: " /bin/codex "})
	if !ok || codexSpec.Path != "/bin/codex" {
		t.Fatalf("codex spec = %+v, %v", codexSpec, ok)
	}
	codexArgs := strings.Join(codexSpec.Args, " ")
	for _, want := range []string{"exec", "--ephemeral", "--sandbox read-only", "--skip-git-repo-check", "--color never"} {
		if !strings.Contains(codexArgs, want) {
			t.Fatalf("codex predictor args %q lack %q", codexArgs, want)
		}
	}
	agySpec, ok := predictorSpec(agent.Antigravity, config.Tools{Antigravity: " /bin/agy "})
	if !ok || agySpec.Path != "/bin/agy" || len(agySpec.Args) == 0 || agySpec.Args[len(agySpec.Args)-1] != "-p" {
		t.Fatalf("agy predictor must place -p last before prompt: %+v", agySpec)
	}
}

// TestPromptPredictorRunsWithTheSessionsProjectEnv sends a prediction the
// way the session's agent goes: a project may set its own account or
// endpoint, and the prediction carries the conversation.
func TestPromptPredictorRunsWithTheSessionsProjectEnv(t *testing.T) {
	cli := fakeCLI(t, "claude", `echo "$BASE_MARK $PROJECT_MARK"`)
	base := []string{"PATH=" + os.Getenv("PATH"), "BASE_MARK=app"}
	preds := newPromptPredictors(config.Tools{Claude: cli}, base)
	out, err := preds[agent.Claude](context.Background(), "predict", []string{"PROJECT_MARK=billing"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out); got != "app billing" {
		t.Fatalf("predictor env gave %q, want the app's and the project's", got)
	}
	// Without a project environment the app's own stays as it was.
	out, err = preds[agent.Claude](context.Background(), "predict", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out); got != "app" {
		t.Fatalf("predictor env gave %q, want the app's alone", got)
	}

	// Shared-process Codex & Antigravity sessions run with base env, not per-session
	// project overrides, so their predictions stay on base env.
	for _, tc := range []struct {
		p     agent.Provider
		tools config.Tools
	}{
		{agent.Antigravity, config.Tools{Antigravity: fakeCLI(t, "agy", `echo "$BASE_MARK"`)}},
		{agent.Codex, config.Tools{Codex: fakeCLI(t, "codex", `echo "$BASE_MARK"`)}},
	} {
		preds := newPromptPredictors(tc.tools, base)
		out, err = preds[tc.p](context.Background(), "predict", []string{"BASE_MARK=project-override"})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(out); got != "app" {
			t.Fatalf("%s predictor env gave %q, want base app route", tc.p, got)
		}
	}
}
