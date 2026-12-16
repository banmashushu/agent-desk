package desktop

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent-desk/internal/config"
	"agent-desk/internal/gitx"
	"agent-desk/internal/proc"
	"agent-desk/internal/quota"
	"agent-desk/internal/store"
	"agent-desk/internal/tasks"
	"agent-desk/internal/todos"
	"agent-desk/internal/workflow"
)

// dataDir is ~/.agent-desk, where agent-desk keeps its state.
func dataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home directory: %w", err)
	}
	return filepath.Join(home, ".agent-desk"), nil
}

// openSettings opens the settings in dir. Unreadable settings are logged and
// the defaults used, until the user saves new ones.
func openSettings(dir string, logger *slog.Logger) *config.Store {
	s, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		logger.Warn("settings unreadable; using the defaults", "error", err)
	}
	return s
}

// openEnvironments opens the user's saved project environments in dir.
func openEnvironments(dir string, logger *slog.Logger) *config.Environments {
	e, err := config.OpenEnvironments(filepath.Join(dir, "environments.json"))
	if err != nil {
		logger.Warn("project environments unreadable", "error", err)
	}
	return e
}

// openSnippets opens the user's saved prompt snippets in dir.
func openSnippets(dir string, logger *slog.Logger) *config.Snippets {
	s, err := config.OpenSnippets(filepath.Join(dir, "snippets.json"))
	if err != nil {
		logger.Warn("prompt snippets unreadable", "error", err)
	}
	return s
}

func openWorkflows(dir string, logger *slog.Logger) *config.Workflows {
	w, err := config.OpenWorkflows(filepath.Join(dir, "workflows.json"))
	if err != nil {
		logger.Warn("visual workflows unreadable", "error", err)
	}
	return w
}

func openAutomations(dir string, logger *slog.Logger) *config.Automations {
	a, err := config.OpenAutomations(filepath.Join(dir, "automations.json"))
	if err != nil {
		logger.Warn("automations unreadable", "error", err)
	}
	return a
}

func openMemories(dir string, logger *slog.Logger) *config.MemoryStore {
	m, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		logger.Warn("project memories unreadable", "error", err)
	}
	return m
}

func openPreviewAuth(dir string, logger *slog.Logger) *config.PreviewAuthStore {
	p, err := config.OpenPreviewAuth(filepath.Join(dir, "preview_auth.json"))
	if err != nil {
		logger.Warn("preview auth profiles unreadable", "error", err)
	}
	return p
}

func openSuggestions(dir string, logger *slog.Logger) *config.Suggestions {
	s, err := config.OpenSuggestions(filepath.Join(dir, "suggestions.json"))
	if err != nil {
		logger.Warn("prompt suggestion cache unreadable", "error", err)
	}
	return s
}

func openCustomAgents(dir string, logger *slog.Logger) *config.CustomAgentsStore {
	s, err := config.OpenCustomAgents(filepath.Join(dir, "agents.json"))
	if err != nil {
		logger.Warn("custom agents unreadable", "error", err)
	}
	return s
}

func openProfiles(dir string, logger *slog.Logger) *config.ProfilesStore {
	s, err := config.OpenProfiles(filepath.Join(dir, "profiles.json"))
	if err != nil {
		logger.Warn("agent profiles & squads unreadable", "error", err)
	}
	return s
}

func openTasks(dir string, logger *slog.Logger) *tasks.Store {
	s, err := tasks.Open(filepath.Join(dir, "tasks.json"))
	if err != nil {
		logger.Warn("kanban tasks unreadable", "error", err)
		return tasks.NewMemoryStore()
	}
	return s
}

func openTodos(dir string, logger *slog.Logger) *todos.Store {
	s, err := todos.Open(filepath.Join(dir, "todos.json"))
	if err != nil {
		logger.Warn("workbench todos unreadable", "error", err)
	}
	return s
}

func openAccounts(dir string, logger *slog.Logger) *config.AccountsStore {
	s, err := config.OpenAccounts(filepath.Join(dir, "accounts.json"))
	if err != nil {
		logger.Warn("multi-account pool unreadable", "error", err)
		return config.NewMemoryAccountsStore()
	}
	return s
}

func openWorkflowRuns(dir string, logger *slog.Logger) *workflow.RunStore {
	s, err := workflow.OpenRunStore(filepath.Join(dir, "workflow-runs.json"))
	if err != nil {
		logger.Warn("workflow run history unreadable", "error", err)
	}
	return s
}

// findTool is the program to run for a tool: the path the settings chose,
// while it is still a program, or else the one on the login shell's PATH.
func findTool(name, chosen string, env []string, logger *slog.Logger) (string, error) {
	if chosen != "" {
		err := config.CheckProgram(chosen)
		if err == nil {
			return chosen, nil
		}
		logger.Warn("the chosen program is unusable; looking on PATH", "tool", name, "path", chosen, "error", err)
	}
	return proc.LookPath(name, envValue(env, "PATH"))
}

// findWorktrees is how sessions get their own git worktrees, under
// ~/.agent-desk/worktrees; nil without git or a home directory.
func findWorktrees(gitPath string, env []string) *gitx.Worktrees {
	dir, err := dataDir()
	if err != nil || gitPath == "" {
		return nil
	}
	return &gitx.Worktrees{Git: gitx.Git{Path: gitPath, Env: env}, Root: filepath.Join(dir, "worktrees")}
}

// openSessions opens the session store in ~/.agent-desk. When it cannot,
// sessions live in a temporary directory for this run.
func openSessions(logger *slog.Logger) (*store.Sessions, error) {
	if dir, err := dataDir(); err == nil {
		s, err := store.OpenSessions(dir)
		if err == nil {
			return s, nil
		}
		logger.Warn("session store unreadable; sessions will not be kept", "error", err)
	}
	dir, err := os.MkdirTemp("", "agent-desk-sessions-")
	if err != nil {
		return nil, fmt.Errorf("no directory to keep sessions in: %w", err)
	}
	return store.OpenSessions(dir)
}

// openLedger returns the reset-credit ledger, or a nil Ledger interface when
// it cannot be read: a nil *store.Ledger in the interface would not be nil.
func openLedger(logger *slog.Logger) quota.Ledger {
	dir, err := dataDir()
	if err != nil {
		logger.Warn("no home directory; reset cards are off", "error", err)
		return nil
	}
	ledger, err := store.OpenLedger(filepath.Join(dir, "reset-credits.json"), time.Now)
	if err != nil {
		logger.Warn("reset-credit ledger unreadable; reset cards are off", "error", err)
		return nil
	}
	return ledger
}

// agentEnv is the environment for the agents' programs: the login shell's
// PATH, which an app opened from the Finder lacks, and no API credentials.
func agentEnv(logger *slog.Logger) []string {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), shellTimeout)
	defer cancel()
	path, err := proc.LoginPath(ctx, shell)
	if err != nil {
		logger.Warn("login shell PATH unavailable; using a fallback", "error", err)
		path = proc.FallbackPath(os.Getenv("PATH"))
	}
	return proc.WithPath(proc.CleanEnv(os.Environ()), path)
}

func envValue(env []string, name string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v
		}
	}
	return ""
}
