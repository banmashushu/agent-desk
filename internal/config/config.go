// Package config keeps the user's settings, in a private file written
// whole and atomically.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"

	"agent-desk/internal/agent"
	"agent-desk/internal/store"
)

// Version is the settings file's format.
const Version = 1

// Settings are what the settings page changes.
type Settings struct {
	Version int `json:"version"`
	// Tools are the programs agent-desk runs; an empty path finds the
	// program on the login shell's PATH. They apply from the next start.
	Tools Tools `json:"tools"`
	// Worktree is the new-session dialog's default: a session in its own
	// git worktree.
	Worktree bool `json:"worktree"`
	// CodexPermission, ClaudePermission, AntigravityPermission, and
	// ProviderPermissions are how freely the sessions the user starts work at first.
	CodexPermission       agent.Permission                    `json:"codexPermission"`
	ClaudePermission      agent.Permission                    `json:"claudePermission"`
	AntigravityPermission agent.Permission                    `json:"antigravityPermission"`
	ProviderPermissions   map[agent.Provider]agent.Permission `json:"providerPermissions,omitempty"`
	// DefaultModels are the default models new user sessions start with, by agent.
	DefaultModels ChildModels `json:"defaultModels"`
	// ChildModels are the models the agents a session starts run.
	ChildModels ChildModels `json:"childModels"`
	// PlannerProvider and PlannerModel optionally pin the AI engine and model
	// used by Agent Desk's Dynamic Task Planner (empty auto-routes a lightweight model).
	PlannerProvider agent.Provider `json:"plannerProvider,omitempty"`
	PlannerModel    string         `json:"plannerModel,omitempty"`
	// Notify chooses the system notifications shown while agent-desk is
	// in the background.
	Notify Notify `json:"notify"`
	// Editor names the preferred IDE ("goland", "cursor", "vscode", "zed");
	// empty auto-detects from installed macOS applications.
	Editor string `json:"editor,omitempty"`
	// Appearance is how the window's text looks.
	Appearance Appearance `json:"appearance"`
	// Companion is the pinned personal assistant ("Dot") at the top of the sidebar.
	Companion Companion `json:"companion"`
	// NavCollapsed collapses the sidebar hub navigation rail into a compact icon bar.
	NavCollapsed bool `json:"navCollapsed,omitempty"`
	// SidebarFoldedProjects persists collapsed sidebar project folder paths across restarts.
	SidebarFoldedProjects []string `json:"sidebarFoldedProjects,omitempty"`
	// SidebarPinnedProjects persists pinned sidebar project folder paths sorted to the top.
	SidebarPinnedProjects []string `json:"sidebarPinnedProjects,omitempty"`
	// SidebarViewMode persists the sidebar session layout ("projects" or "recent").
	SidebarViewMode string `json:"sidebarViewMode,omitempty"`
	// SidebarSeen persists the last-seen UnixNano timestamp per live session ID
	// so unread / failed attention state survives restarts accurately.
	SidebarSeen map[string]int64 `json:"sidebarSeen,omitempty"`
	// SidebarFollowUp persists session IDs explicitly flagged by the user as
	// "Follow up / 待继续" so unfinished work stays surfaced across restarts.
	SidebarFollowUp []string `json:"sidebarFollowUp,omitempty"`
	// SidebarDismissed persists the UnixNano timestamp at which auto follow-up
	// signals (draft, steps, plan, worktree) were explicitly dismissed for a session.
	SidebarDismissed map[string]int64 `json:"sidebarDismissed,omitempty"`
	// BrowserUse configures background Chrome automation exposed via MCP.
	BrowserUse BrowserUseSettings `json:"browserUse"`
	// ClaudeChrome enables Claude Code's built-in Claude in Chrome integration
	// by passing --chrome to interactive Claude sessions (omitted when false,
	// in Plan mode, or in headless CLI/daemon runs).
	ClaudeChrome bool `json:"claudeChrome"`
	// ComputerUse configures background-first desktop automation exposed via MCP.
	ComputerUse ComputerUseSettings `json:"computerUse"`
	// Remote configures the opt-in mobile/LAN Remote Approval & Webhook bridge.
	Remote RemoteSettings `json:"remote"`
	// Routing configures quota-aware engine selection, fallback chains, and USD guardrails.
	Routing RoutingSettings `json:"routing"`
	// OnboardingDone records that the first-run getting started guide was completed or dismissed.
	OnboardingDone bool `json:"onboardingDone,omitempty"`
}

// Tools are the absolute paths of the programs agent-desk runs.
type Tools struct {
	Claude      string `json:"claude"`
	Codex       string `json:"codex"`
	Antigravity string `json:"antigravity"`
	Git         string `json:"git"`
}

// Notify chooses what is worth a notification.
type Notify struct {
	// Approvals: an agent waits for the user's yes.
	Approvals bool `json:"approvals"`
	// Finished: a session the user started finished its turn.
	Finished bool `json:"finished"`
	// Quota: a quota window is nearly used up.
	Quota bool `json:"quota"`
}

// Defaults are the settings before the user changes any.
func Defaults() Settings {
	return Settings{
		Version: Version, Notify: Notify{Approvals: true, Finished: true, Quota: true},
		CodexPermission:       agent.DefaultPermission(agent.Codex),
		ClaudePermission:      agent.DefaultPermission(agent.Claude),
		AntigravityPermission: agent.DefaultPermission(agent.Antigravity),
		Companion:             DefaultCompanion(),
		BrowserUse:            DefaultBrowserUse(),
		ClaudeChrome:          true,
		ComputerUse:           DefaultComputerUse(),
		Remote:                DefaultRemoteSettings(),
		Routing:               DefaultRoutingSettings(),
	}
}

// Permission is how freely a new session of provider p works at first.
func (s Settings) Permission(p agent.Provider) agent.Permission {
	switch p {
	case agent.Claude:
		return agent.FitPermission(p, s.ClaudePermission)
	case agent.Codex:
		return agent.FitPermission(p, s.CodexPermission)
	case agent.Antigravity:
		return agent.FitPermission(p, s.AntigravityPermission)
	default:
		if perm, ok := s.ProviderPermissions[p]; ok && perm != "" {
			return agent.FitPermission(p, perm)
		}
		return agent.DefaultPermission(p)
	}
}

// SetPermission sets the default new-session permission for provider p.
func (s *Settings) SetPermission(p agent.Provider, perm agent.Permission) {
	switch p {
	case agent.Claude:
		s.ClaudePermission = perm
	case agent.Codex:
		s.CodexPermission = perm
	case agent.Antigravity:
		s.AntigravityPermission = perm
	default:
		if perm == "" || perm == agent.DefaultPermission(p) {
			delete(s.ProviderPermissions, p)
			if len(s.ProviderPermissions) == 0 {
				s.ProviderPermissions = nil
			}
			return
		}
		if s.ProviderPermissions == nil {
			s.ProviderPermissions = map[agent.Provider]agent.Permission{}
		}
		s.ProviderPermissions[p] = perm
	}
}

// Clone returns a copy of s whose maps and slices can be modified independently.
func (s Settings) Clone() Settings {
	if len(s.ProviderPermissions) > 0 {
		s.ProviderPermissions = maps.Clone(s.ProviderPermissions)
	} else {
		s.ProviderPermissions = nil
	}
	s.DefaultModels = s.DefaultModels.Clone()
	s.ChildModels = s.ChildModels.Clone()
	if len(s.SidebarFoldedProjects) > 0 {
		s.SidebarFoldedProjects = slices.Clone(s.SidebarFoldedProjects)
	} else {
		s.SidebarFoldedProjects = nil
	}
	if len(s.SidebarPinnedProjects) > 0 {
		s.SidebarPinnedProjects = slices.Clone(s.SidebarPinnedProjects)
	} else {
		s.SidebarPinnedProjects = nil
	}
	if len(s.SidebarSeen) > 0 {
		s.SidebarSeen = maps.Clone(s.SidebarSeen)
	} else {
		s.SidebarSeen = nil
	}
	if len(s.SidebarFollowUp) > 0 {
		s.SidebarFollowUp = slices.Clone(s.SidebarFollowUp)
	} else {
		s.SidebarFollowUp = nil
	}
	if len(s.SidebarDismissed) > 0 {
		s.SidebarDismissed = maps.Clone(s.SidebarDismissed)
	} else {
		s.SidebarDismissed = nil
	}
	s.Routing = s.Routing.Clone()
	return s
}

// Equal reports whether s and other represent the same settings.
func (s Settings) Equal(other Settings) bool {
	if !maps.Equal(s.ProviderPermissions, other.ProviderPermissions) ||
		!maps.Equal(s.DefaultModels.Extra, other.DefaultModels.Extra) ||
		!maps.Equal(s.ChildModels.Extra, other.ChildModels.Extra) ||
		!slices.Equal(s.SidebarFoldedProjects, other.SidebarFoldedProjects) ||
		!slices.Equal(s.SidebarPinnedProjects, other.SidebarPinnedProjects) ||
		!maps.Equal(s.SidebarSeen, other.SidebarSeen) ||
		!slices.Equal(s.SidebarFollowUp, other.SidebarFollowUp) ||
		!maps.Equal(s.SidebarDismissed, other.SidebarDismissed) ||
		!s.Routing.Equal(other.Routing) {
		return false
	}
	s.ProviderPermissions, other.ProviderPermissions = nil, nil
	s.DefaultModels.Extra, other.DefaultModels.Extra = nil, nil
	s.ChildModels.Extra, other.ChildModels.Extra = nil, nil
	s.SidebarFoldedProjects, other.SidebarFoldedProjects = nil, nil
	s.SidebarPinnedProjects, other.SidebarPinnedProjects = nil, nil
	s.SidebarSeen, other.SidebarSeen = nil, nil
	s.SidebarFollowUp, other.SidebarFollowUp = nil, nil
	s.SidebarDismissed, other.SidebarDismissed = nil, nil
	s.Routing.FallbackOrder, other.Routing.FallbackOrder = nil, nil
	return reflect.DeepEqual(s, other)
}

// ErrBadPermission is returned for a permission an agent does not offer.
var ErrBadPermission = errors.New("config: the agent does not offer that permission")

func (s Settings) checkPermissions() error {
	if !slices.Contains(agent.Permissions(agent.Codex), s.CodexPermission) ||
		!slices.Contains(agent.Permissions(agent.Claude), s.ClaudePermission) ||
		(s.AntigravityPermission != "" && !slices.Contains(agent.Permissions(agent.Antigravity), s.AntigravityPermission)) {
		return ErrBadPermission
	}
	for p, perm := range s.ProviderPermissions {
		if perm != "" && !slices.Contains(agent.Permissions(p), perm) {
			return ErrBadPermission
		}
	}
	return nil
}

var (
	ErrNotAbsolute = errors.New("not an absolute path")
	ErrNotFound    = errors.New("no such file")
	ErrNotProgram  = errors.New("not a program")
)

// ToolError says which tool's path is wrong.
type ToolError struct {
	Tool string // "claude", "codex" or "git"
	Err  error
}

func (e *ToolError) Error() string { return fmt.Sprintf("config: %s: %v", e.Tool, e.Err) }
func (e *ToolError) Unwrap() error { return e.Err }

// CheckProgram checks that path is empty, or an executable file named by
// its absolute path.
func CheckProgram(path string) error {
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		return ErrNotAbsolute
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrNotProgram
	}
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".exe", ".cmd", ".bat", ".com":
			return nil
		default:
			return ErrNotProgram
		}
	}
	if info.Mode().Perm()&0o111 == 0 {
		return ErrNotProgram
	}
	return nil
}

// CheckChanged checks the paths that differ from before's: a saved path
// that stopped working, as after an upgrade moved the program, does not
// block saving other settings.
func (t Tools) CheckChanged(before Tools) error {
	tools := []struct{ name, path, was string }{
		{"claude", t.Claude, before.Claude},
		{"codex", t.Codex, before.Codex},
		{"antigravity", t.Antigravity, before.Antigravity},
		{"git", t.Git, before.Git},
	}
	for _, tool := range tools {
		if tool.path == tool.was {
			continue
		}
		if err := CheckProgram(tool.path); err != nil {
			return &ToolError{Tool: tool.name, Err: err}
		}
	}
	return nil
}

// Store holds the settings and the file they are kept in. It is safe for
// concurrent use.
type Store struct {
	path string

	mu  sync.Mutex
	cur Settings
}

// Open reads the settings at path; a missing file gives the defaults. A
// file it cannot read is an error, with a store holding the defaults, which
// a save replaces.
func Open(path string) (*Store, error) {
	s := &Store{path: path, cur: Defaults()}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("config: read %s: %w", path, err)
	}
	read := Defaults()
	if err := json.Unmarshal(data, &read); err != nil {
		return s, fmt.Errorf("config: %s is unreadable: %w", path, err)
	}
	// Before permissions, one switch made Codex sessions ask.
	var old struct {
		AskEveryChange bool `json:"askEveryChange"`
	}
	if json.Unmarshal(data, &old) == nil && old.AskEveryChange && !strings.Contains(string(data), `"codexPermission"`) {
		read.CodexPermission = agent.PermissionAsk
	}
	read.CodexPermission = agent.FitPermission(agent.Codex, read.CodexPermission)
	read.ClaudePermission = agent.FitPermission(agent.Claude, read.ClaudePermission)
	read.AntigravityPermission = agent.FitPermission(agent.Antigravity, read.AntigravityPermission)
	for p, perm := range read.ProviderPermissions {
		if p == "" || perm == "" {
			delete(read.ProviderPermissions, p)
			continue
		}
		read.ProviderPermissions[p] = agent.FitPermission(p, perm)
	}
	read.Version = Version
	s.cur = read.Clone()
	return s, nil
}

// Get returns a copy of the settings.
func (s *Store) Get() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur.Clone()
}

// Save checks the paths next changes and keeps it. Bad settings, or a
// failed write, leave the settings as they were.
func (s *Store) Save(next Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next = next.Clone()
	if err := next.Tools.CheckChanged(s.cur.Tools); err != nil {
		return err
	}
	if err := next.checkPermissions(); err != nil {
		return err
	}
	if err := next.Appearance.check(); err != nil {
		return err
	}
	next.Version = Version
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode: %w", err)
	}
	if err := store.WriteFileAtomic(s.path, data); err != nil {
		return fmt.Errorf("config: save: %w", err)
	}
	s.cur = next.Clone()
	return nil
}
