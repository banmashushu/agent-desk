package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"agent-desk/internal/agent"
)

func program(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAMissingFileGivesTheDefaults(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := s.Get()
	if !got.Equal(Defaults()) || !got.Notify.Approvals || !got.Notify.Finished || got.Version != Version {
		t.Fatalf("defaults = %+v", got)
	}
}

func TestSavedSettingsAreReadBackPrivately(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "conf", "settings.json")
	s, _ := Open(path)
	next := s.Get()
	next.Tools.Claude = program(t, dir, "claude")
	next.Worktree, next.CodexPermission, next.ClaudePermission = true, agent.PermissionAsk, agent.PermissionPlan
	next.Notify.Finished = false
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}
	if !s.Get().Equal(next) {
		t.Fatalf("Get after Save = %+v", s.Get())
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Get().Equal(next) {
		t.Fatalf("read back = %+v, want %+v", again.Get(), next)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %o", info.Mode().Perm())
		}
	}
}

func TestFieldsMissingFromTheFileKeepTheirDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{"version":1,"worktree":true}`), 0o600)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get(); !got.Worktree || !got.Notify.Approvals || !got.Notify.Finished || !got.ClaudeChrome {
		t.Fatalf("got %+v", got)
	}
	next := s.Get()
	next.ClaudeChrome = false
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Get().ClaudeChrome {
		t.Fatalf("expected ClaudeChrome=false to persist across reopen")
	}
}

func TestAnUnreadableFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{not json`), 0o600)
	s, err := Open(path)
	if err == nil {
		t.Fatal("corrupt settings opened")
	}
	if s == nil || !s.Get().Equal(Defaults()) {
		t.Fatal("a corrupt file still gives a store with the defaults")
	}
}

func TestBadToolPathsAreNotSaved(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(filepath.Join(dir, "settings.json"))
	plain := filepath.Join(dir, "plain")
	os.WriteFile(plain, nil, 0o644)
	cases := []struct {
		tools Tools
		field string
		want  error
	}{
		{Tools{Claude: "claude"}, "claude", ErrNotAbsolute},
		{Tools{Codex: filepath.Join(dir, "missing")}, "codex", ErrNotFound},
		{Tools{Git: dir}, "git", ErrNotProgram},
		{Tools{Git: plain}, "git", ErrNotProgram},
	}
	for _, tc := range cases {
		next := s.Get()
		next.Tools = tc.tools
		err := s.Save(next)
		var bad *ToolError
		if !errors.As(err, &bad) || bad.Tool != tc.field || !errors.Is(err, tc.want) {
			t.Errorf("Save(%+v) = %v", tc.tools, err)
		}
		if !s.Get().Equal(Defaults()) {
			t.Fatalf("a bad path was kept: %+v", s.Get())
		}
	}
}

func TestCheckProgramTrimsNothingAndAcceptsEmpty(t *testing.T) {
	if err := CheckProgram(""); err != nil {
		t.Fatalf("empty = %v", err)
	}
	if err := CheckProgram(program(t, t.TempDir(), "git")); err != nil {
		t.Fatalf("a program = %v", err)
	}
	if err := CheckProgram(" /bin/sh"); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("leading space = %v", err)
	}
}

func TestSaveFailsWhenTheFolderCannotBeMade(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	os.WriteFile(file, nil, 0o600)
	s, _ := Open(filepath.Join(file, "settings.json"))
	next := s.Get()
	next.Worktree = true
	if err := s.Save(next); err == nil {
		t.Fatal("saved under a file")
	}
	if s.Get().Worktree {
		t.Fatal("a failed save changed the settings")
	}
}

func TestAPathThatStoppedWorkingDoesNotBlockOtherSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	s, _ := Open(path)
	prog := program(t, dir, "codex")
	next := s.Get()
	next.Tools.Codex = prog
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}
	os.Remove(prog) // an upgrade moved it
	reopened, _ := Open(path)
	next = reopened.Get()
	next.Worktree = true
	if err := reopened.Save(next); err != nil {
		t.Fatalf("a switch could not be saved: %v", err)
	}
	next.Tools.Codex = filepath.Join(dir, "elsewhere")
	if err := reopened.Save(next); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a new bad path = %v", err)
	}
}

func TestTheOldAskSwitchBecomesCodexAsking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{"version":1,"askEveryChange":true}`), 0o600)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get(); got.CodexPermission != agent.PermissionAsk || got.ClaudePermission != agent.PermissionAsk {
		t.Fatalf("got %+v", got)
	}
	if s.Get().Permission(agent.Codex) != agent.PermissionAsk || Defaults().Permission(agent.Codex) != agent.PermissionEdit {
		t.Fatal("Permission reads the wrong agent's setting")
	}
}

func TestAPermissionTheAgentLacksIsNotSaved(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "settings.json"))
	next := s.Get()
	next.CodexPermission = "bypassPermissions"
	if err := s.Save(next); !errors.Is(err, ErrBadPermission) {
		t.Fatalf("Codex with unsupported permission = %v", err)
	}
}
