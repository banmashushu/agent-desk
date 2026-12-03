package agent

import (
	"strings"
	"sync"
)

// Protocol identifies the wire protocol used to drive an AI coding agent CLI.
type Protocol string

const (
	ProtocolAuto   Protocol = "auto"   // auto-probe ACP / Claude stream-json / CLI prompt
	ProtocolACP    Protocol = "acp"    // Agent Client Protocol (JSON-RPC 2.0 over stdio)
	ProtocolClaude Protocol = "claude" // Claude Code stream-json over stdio
	ProtocolCodex  Protocol = "codex"  // Codex app-server JSON-RPC over stdio
	ProtocolCLI    Protocol = "cli"    // Universal prompt-per-turn streaming CLI
)

// Valid reports whether proto is a recognized wire protocol.
func (proto Protocol) Valid() bool {
	switch proto {
	case ProtocolAuto, ProtocolACP, ProtocolClaude, ProtocolCodex, ProtocolCLI:
		return true
	default:
		return false
	}
}

// ProviderInfo describes a built-in, auto-discovered, or user-configured AI
// coding agent available in Agent Desk.
type ProviderInfo struct {
	ID          Provider `json:"id"`
	Name        string   `json:"name"`
	Protocol    Protocol `json:"protocol"`
	Binary      string   `json:"binary"`
	Args        []string `json:"args,omitempty"`
	AccentHex   string   `json:"accentHex,omitempty"`
	BuiltIn     bool     `json:"builtIn,omitempty"`
	AutoFound   bool     `json:"autoFound,omitempty"`
	Custom      bool     `json:"custom,omitempty"`
	Enabled     bool     `json:"enabled"`
	InstallHint string   `json:"installHint,omitempty"`
	// PermissionArgs are, for a prompt-per-turn CLI agent, the extra launch
	// arguments that hold it to each permission it can work in. Agent Desk
	// starts it only in these: none listed means it runs unattended, as
	// PermissionAuto only.
	PermissionArgs map[Permission][]string `json:"permissionArgs,omitempty"`
}

var (
	providerInfoMu sync.RWMutex
	providerInfos  = map[Provider]ProviderInfo{
		Claude:      {ID: Claude, Name: "Claude", Protocol: ProtocolClaude, BuiltIn: true, Enabled: true},
		Codex:       {ID: Codex, Name: "Codex", Protocol: ProtocolCodex, BuiltIn: true, Enabled: true},
		Antigravity: {ID: Antigravity, Name: "Antigravity", Protocol: ProtocolACP, BuiltIn: true, Enabled: true},
	}
)

// RegisterProviderInfo records display & protocol metadata for provider info.ID.
func RegisterProviderInfo(info ProviderInfo) {
	if !info.ID.Valid() {
		return
	}
	if info.Name == "" {
		info.Name = defaultProviderTitle(info.ID)
	}
	providerInfoMu.Lock()
	providerInfos[info.ID] = info
	providerInfoMu.Unlock()
}

// UnregisterProviderInfo removes non-built-in provider metadata.
func UnregisterProviderInfo(p Provider) {
	if p.BuiltIn() {
		return
	}
	providerInfoMu.Lock()
	delete(providerInfos, p)
	providerInfoMu.Unlock()
}

// LookupProviderInfo returns the registered metadata for provider p, if any.
func LookupProviderInfo(p Provider) (ProviderInfo, bool) {
	providerInfoMu.RLock()
	info, ok := providerInfos[p]
	providerInfoMu.RUnlock()
	return info, ok
}

// ProviderDisplayName returns the human-friendly label for provider p.
func ProviderDisplayName(p Provider) string {
	if info, ok := LookupProviderInfo(p); ok && info.Name != "" {
		return info.Name
	}
	return defaultProviderTitle(p)
}

func defaultProviderTitle(p Provider) string {
	s := strings.TrimSpace(string(p))
	if s == "" {
		return ""
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' })
	for i, part := range parts {
		if len(part) > 0 {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, " ")
}

// CLIPermissions are the permissions a prompt-per-turn CLI agent with
// these permission arguments can be held to, most careful first: those
// listed, or PermissionAuto alone when none are, as it then runs
// unattended.
func CLIPermissions(args map[Permission][]string) []Permission {
	if len(args) == 0 {
		return []Permission{PermissionAuto}
	}
	var out []Permission
	for _, p := range Permissions("") {
		if _, ok := args[p]; ok {
			out = append(out, p)
		}
	}
	return out
}

// SupportedPermissions are the permissions agent p can really be held to,
// most careful first: every one Permissions offers, except for an agent
// registered as a prompt-per-turn CLI, which has no way to ask the user or
// stay read-only beyond what its permission arguments give it. An agent
// started in another one refuses to start (ErrPermissionUnsupported); it
// is never moved to a freer one in its place.
func SupportedPermissions(p Provider) []Permission {
	if info, ok := LookupProviderInfo(p); ok && info.Protocol == ProtocolCLI {
		return CLIPermissions(info.PermissionArgs)
	}
	return Permissions(p)
}

// Supports reports whether agent p can be held to permission perm.
func Supports(p Provider, perm Permission) bool {
	for _, q := range SupportedPermissions(p) {
		if q == perm {
			return true
		}
	}
	return false
}
