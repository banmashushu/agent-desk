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

// Capabilities declares how a coding agent behaves so session management,
// permissions, rules, skills, and UI controls stay data-driven rather than
// hardcoding built-in provider IDs.
type Capabilities struct {
	// QueuesWhileBusy reports whether follow-up messages sent during a running
	// turn wait in the visible queue instead of mid-turn steering.
	QueuesWhileBusy bool `json:"queuesWhileBusy,omitempty"`
	// PerSessionProcess reports whether each session spawns its own subprocess
	// (e.g. Claude CLI) as opposed to multiplexing on a shared server.
	PerSessionProcess bool `json:"perSessionProcess,omitempty"`
	// SupportsResume reports whether an evicted process can resume seamlessly.
	SupportsResume bool `json:"supportsResume,omitempty"`
	// OrthogonalPlanMode reports whether Plan mode toggles independently of
	// the execution approval permission (e.g. Codex).
	OrthogonalPlanMode bool `json:"orthogonalPlanMode,omitempty"`
	// DefaultPermission is how the agent starts when no permission is chosen.
	DefaultPermission Permission `json:"defaultPermission,omitempty"`
	// EditFreedomLevel is the freedom rank of PermissionEdit: 2 (file edits
	// only, asks before commands) or 3 (sandboxed commands unasked, e.g. Codex).
	EditFreedomLevel int `json:"editFreedomLevel,omitempty"`
	// SupportsServiceTier reports whether the agent exposes a Fast/priority tier.
	SupportsServiceTier bool `json:"supportsServiceTier,omitempty"`
	// SupportsChildAgent reports whether sessions can delegate child tasks to it.
	SupportsChildAgent bool `json:"supportsChildAgent,omitempty"`
	// SupportsQuota reports whether native quota windows are probed for it.
	SupportsQuota bool `json:"supportsQuota,omitempty"`
	// SkillPrefix is the composer trigger prefix for skills ("$" or "/").
	SkillPrefix string `json:"skillPrefix,omitempty"`
	// RulesFile is the default workspace rules file read by this agent.
	RulesFile string `json:"rulesFile,omitempty"`
}

// DefaultCapabilities derives canonical runtime capabilities from an agent's
// ID and wire protocol.
func DefaultCapabilities(p Provider, proto Protocol) Capabilities {
	if proto == "" {
		switch p {
		case Codex:
			proto = ProtocolCodex
		case Claude:
			proto = ProtocolClaude
		case Antigravity:
			proto = ProtocolACP
		}
	}
	switch proto {
	case ProtocolCodex:
		return Capabilities{
			QueuesWhileBusy:     false,
			PerSessionProcess:   false,
			SupportsResume:      false,
			OrthogonalPlanMode:  true,
			DefaultPermission:   PermissionEdit,
			EditFreedomLevel:    3,
			SupportsServiceTier: true,
			SupportsChildAgent:  true,
			SupportsQuota:       p == Codex,
			SkillPrefix:         "$",
			RulesFile:           "AGENTS.md",
		}
	case ProtocolClaude:
		return Capabilities{
			QueuesWhileBusy:    true,
			PerSessionProcess:  true,
			SupportsResume:     true,
			OrthogonalPlanMode: false,
			DefaultPermission:  PermissionAsk,
			EditFreedomLevel:   2,
			SupportsChildAgent: true,
			SupportsQuota:      p == Claude,
			SkillPrefix:        "/",
			RulesFile:          "CLAUDE.md",
		}
	case ProtocolACP:
		rules := "AGENTS.md"
		if p == Antigravity || strings.Contains(strings.ToLower(string(p)), "gemini") {
			rules = ".gemini/GEMINI.md"
		}
		return Capabilities{
			QueuesWhileBusy:    true,
			PerSessionProcess:  false,
			SupportsResume:     false,
			OrthogonalPlanMode: false,
			DefaultPermission:  PermissionAsk,
			EditFreedomLevel:   2,
			SupportsChildAgent: true,
			SupportsQuota:      p == Antigravity,
			SkillPrefix:        "/",
			RulesFile:          rules,
		}
	default: // ProtocolCLI or ProtocolAuto
		return Capabilities{
			QueuesWhileBusy:    true,
			PerSessionProcess:  true,
			SupportsResume:     false,
			OrthogonalPlanMode: false,
			DefaultPermission:  PermissionAsk,
			EditFreedomLevel:   2,
			SupportsChildAgent: true,
			SupportsQuota:      false,
			SkillPrefix:        "/",
			RulesFile:          "AGENTS.md",
		}
	}
}

func fillMissingCapabilities(info *ProviderInfo) {
	def := DefaultCapabilities(info.ID, info.Protocol)
	// When no explicit capabilities were filled in (zero value), inherit full defaults.
	if info.Caps == (Capabilities{}) {
		info.Caps = def
		return
	}
	if !info.Caps.DefaultPermission.Valid() {
		info.Caps.DefaultPermission = def.DefaultPermission
	}
	if info.Caps.EditFreedomLevel <= 0 {
		info.Caps.EditFreedomLevel = def.EditFreedomLevel
	}
	if info.Caps.SkillPrefix == "" {
		info.Caps.SkillPrefix = def.SkillPrefix
	}
	if info.Caps.RulesFile == "" {
		info.Caps.RulesFile = def.RulesFile
	}
}

// ProviderInfo describes a built-in, auto-discovered, or user-configured AI
// coding agent available in Agent Desk.
type ProviderInfo struct {
	ID          Provider     `json:"id"`
	Name        string       `json:"name"`
	Protocol    Protocol     `json:"protocol"`
	Binary      string       `json:"binary"`
	Args        []string     `json:"args,omitempty"`
	AccentHex   string       `json:"accentHex,omitempty"`
	BuiltIn     bool         `json:"builtIn,omitempty"`
	AutoFound   bool         `json:"autoFound,omitempty"`
	Custom      bool         `json:"custom,omitempty"`
	Enabled     bool         `json:"enabled"`
	InstallHint string       `json:"installHint,omitempty"`
	Caps        Capabilities `json:"caps,omitempty"`
	// PermissionArgs are, for a prompt-per-turn CLI agent, the extra launch
	// arguments that hold it to each permission it can work in. Agent Desk
	// starts it only in these: none listed means it runs unattended, as
	// PermissionAuto only.
	PermissionArgs map[Permission][]string `json:"permissionArgs,omitempty"`
}

var (
	providerInfoMu sync.RWMutex
	providerInfos  = map[Provider]ProviderInfo{
		Claude:      {ID: Claude, Name: "Claude", Protocol: ProtocolClaude, BuiltIn: true, Enabled: true, Caps: DefaultCapabilities(Claude, ProtocolClaude)},
		Codex:       {ID: Codex, Name: "Codex", Protocol: ProtocolCodex, BuiltIn: true, Enabled: true, Caps: DefaultCapabilities(Codex, ProtocolCodex)},
		Antigravity: {ID: Antigravity, Name: "Antigravity", Protocol: ProtocolACP, BuiltIn: true, Enabled: true, Caps: DefaultCapabilities(Antigravity, ProtocolACP)},
	}
)

// RegisterProviderInfo records and returns the provider metadata with defaults applied.
func RegisterProviderInfo(info ProviderInfo) ProviderInfo {
	if !info.ID.Valid() {
		return info
	}
	if info.Name == "" {
		info.Name = defaultProviderTitle(info.ID)
	}
	fillMissingCapabilities(&info)
	providerInfoMu.Lock()
	providerInfos[info.ID] = info
	providerInfoMu.Unlock()
	return info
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

// CapabilitiesFor returns the effective capabilities for provider p, falling
// back to protocol-inferred defaults when p is not explicitly registered.
func CapabilitiesFor(p Provider) Capabilities {
	if info, ok := LookupProviderInfo(p); ok {
		fillMissingCapabilities(&info)
		return info.Caps
	}
	return DefaultCapabilities(p, "")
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
