// Package discovery automatically discovers installed AI coding agent CLIs
// on the user's machine (both a curated catalog of popular CLIs such as zcode,
// opencode, gemini, goose, kimi, qwen, kiro, copilot, auggie, atomcode AND any
// `*-acp` / `*-acp-server` binary on PATH) and probes their supported wire
// protocol so Agent Desk can integrate them seamlessly with zero manual setup.
package discovery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"agent-desk/internal/agent"
)

const probeTimeout = 3500 * time.Millisecond

// CatalogEntry describes a known AI coding CLI for automatic PATH discovery.
type CatalogEntry struct {
	ID          agent.Provider
	Name        string
	Binaries    []string // tried in priority order
	Protocol    agent.Protocol
	Args        []string // default protocol launch args (nil when ProtocolAuto probes)
	AccentHex   string
	InstallHint string
	// StandaloneACPBins are dedicated ACP wrapper binaries in Binaries that
	// speak ACP directly with empty args (e.g. "zcode-acp-server").
	StandaloneACPBins []string
	// PermissionArgs are, for a CLI protocol entry, the launch arguments
	// that hold it to each permission it can work in (see
	// agent.ProviderInfo.PermissionArgs).
	PermissionArgs map[agent.Permission][]string
}

// BuiltInCatalog returns the curated catalog of third-party AI coding agents
// that Agent Desk automatically detects on startup and on manual rescan.
func BuiltInCatalog() []CatalogEntry {
	return []CatalogEntry{
		{
			ID:                "zcode",
			Name:              "ZCode",
			Binaries:          []string{"zcode-acp-server", "zcode", "zcodex"},
			StandaloneACPBins: []string{"zcode-acp-server"},
			Protocol:          agent.ProtocolAuto,
			AccentHex:         "#6366F1",
			InstallHint:       "npm i -g @zcode/cli",
		},
		{
			ID:          "opencode",
			Name:        "OpenCode",
			Binaries:    []string{"opencode"},
			Protocol:    agent.ProtocolACP,
			Args:        []string{"acp"},
			AccentHex:   "#10B981",
			InstallHint: "brew install opencode",
		},
		{
			ID:          "gemini",
			Name:        "Gemini CLI",
			Binaries:    []string{"gemini"},
			Protocol:    agent.ProtocolACP,
			Args:        []string{"--experimental-acp"},
			AccentHex:   "#3B82F6",
			InstallHint: "npm i -g @google/gemini-cli",
		},
		{
			ID:          "goose",
			Name:        "Goose",
			Binaries:    []string{"goose"},
			Protocol:    agent.ProtocolACP,
			Args:        []string{"acp"},
			AccentHex:   "#F59E0B",
			InstallHint: "brew install block-goose-cli",
		},
		{
			ID:          "kimi",
			Name:        "Kimi Code",
			Binaries:    []string{"kimi"},
			Protocol:    agent.ProtocolACP,
			Args:        []string{"acp"},
			AccentHex:   "#06B6D4",
			InstallHint: "uv tool install kimi-cli",
		},
		{
			ID:          "qwen",
			Name:        "Qwen Code",
			Binaries:    []string{"qwen", "qwen-code"},
			Protocol:    agent.ProtocolAuto,
			AccentHex:   "#8B5CF6",
			InstallHint: "npm i -g @qwen-code/qwen-code",
		},
		{
			ID:          "kiro",
			Name:        "Kiro CLI",
			Binaries:    []string{"kiro-cli", "kiro-cli-chat"},
			Protocol:    agent.ProtocolACP,
			Args:        []string{"acp"},
			AccentHex:   "#EC4899",
			InstallHint: "kiro-cli",
		},
		{
			ID:          "auggie",
			Name:        "Auggie",
			Binaries:    []string{"auggie"},
			Protocol:    agent.ProtocolACP,
			Args:        []string{"--acp"},
			AccentHex:   "#14B8A6",
			InstallHint: "npm i -g @augmentcode/auggie",
		},
		{
			ID:          "copilot",
			Name:        "GitHub Copilot",
			Binaries:    []string{"copilot"},
			Protocol:    agent.ProtocolACP,
			Args:        []string{"--acp"},
			AccentHex:   "#6E40C9",
			InstallHint: "npm i -g @github/copilot",
		},
		{
			ID:          "atomcode",
			Name:        "AtomCode",
			Binaries:    []string{"atomcode"},
			Protocol:    agent.ProtocolAuto,
			AccentHex:   "#F97316",
			InstallHint: "atomcode",
		},
		{
			ID:          "cursor-agent",
			Name:        "Cursor Agent",
			Binaries:    []string{"cursor-agent"},
			Protocol:    agent.ProtocolAuto,
			AccentHex:   "#0EA5E9",
			InstallHint: "cursor-agent",
		},
		{
			ID:          "amp",
			Name:        "Amp",
			Binaries:    []string{"amp"},
			Protocol:    agent.ProtocolAuto,
			AccentHex:   "#EF4444",
			InstallHint: "npm i -g @sourcegraph/amp",
		},
		{
			ID:          "droid",
			Name:        "Factory Droid",
			Binaries:    []string{"droid"},
			Protocol:    agent.ProtocolAuto,
			AccentHex:   "#84CC16",
			InstallHint: "droid",
		},
		{
			ID:       "aider",
			Name:     "Aider",
			Binaries: []string{"aider"},
			Protocol: agent.ProtocolCLI,
			Args:     []string{"--no-auto-commits", "--message"},
			// Aider confirms every edit and command itself unless told to
			// say yes to all; run prompt by prompt nobody can answer it, so
			// it works unattended, as Auto, or not at all.
			PermissionArgs: map[agent.Permission][]string{agent.PermissionAuto: {"--yes-always"}},
			AccentHex:      "#22C55E",
			InstallHint:    "pip install aider-chat",
		},
	}
}

// redundantACPWrappers are standalone ACP adapters for engines that Agent Desk
// already drives natively with richer first-class protocols.
var redundantACPWrappers = map[string]bool{
	"claude-code-acp":  true,
	"claude-agent-acp": true,
	"claude-acp":       true,
	"codex-acp":        true,
	"agy-acp":          true,
}

// Options configures Scan.
type Options struct {
	// Env supplies the login-shell environment (used for PATH).
	Env []string
	// ExtraDirs are additional directories to scan beyond PATH.
	ExtraDirs []string
	// OnlyExtraDirs restricts scanning strictly to ExtraDirs (for deterministic tests).
	OnlyExtraDirs bool
	// SkipProbe disables running `<bin> --help` during unit tests or fast scans.
	SkipProbe bool
}

// Scan discovers installed third-party AI coding CLIs from both the built-in
// catalog and wildcard `*-acp` / `*-acp-server` executables on PATH.
func Scan(ctx context.Context, opts Options) []agent.ProviderInfo {
	dirs := searchDirs(opts)
	seenID := map[agent.Provider]bool{
		agent.Claude:      true,
		agent.Codex:       true,
		agent.Antigravity: true,
	}
	claimedBins := map[string]bool{}
	var found []agent.ProviderInfo

	// 1. Match curated catalog entries in priority order.
	for _, entry := range BuiltInCatalog() {
		for _, bin := range entry.Binaries {
			fullPath := findExecutableInDirs(bin, dirs)
			if fullPath == "" {
				continue
			}
			proto := entry.Protocol
			args := slices.Clone(entry.Args)
			if slices.Contains(entry.StandaloneACPBins, bin) {
				proto = agent.ProtocolACP
				args = []string{}
			} else if proto == agent.ProtocolAuto {
				if opts.SkipProbe {
					proto = agent.ProtocolCLI
					args = []string{"--prompt"}
				} else if p, a, err := ProbeBinary(ctx, fullPath, opts.Env); err == nil {
					proto, args = p, a
				} else {
					// Unknown until a probe answers: listed as found, but
					// no driver runs it (see Drivable), and the next scan
					// asks again.
					proto, args = agent.ProtocolAuto, nil
				}
			}
			seenID[entry.ID] = true
			claimedBins[strings.ToLower(bin)] = true
			info := agent.ProviderInfo{
				ID:          entry.ID,
				Name:        entry.Name,
				Protocol:    proto,
				Binary:      fullPath,
				Args:        args,
				AccentHex:   entry.AccentHex,
				AutoFound:   true,
				Enabled:     true,
				InstallHint: entry.InstallHint,
			}
			if proto == agent.ProtocolCLI {
				info.PermissionArgs = clonePermissionArgs(entry.PermissionArgs)
			}
			found = append(found, info)
			break
		}
	}

	// 2. Wildcard scan for any unknown `*-acp` or `*-acp-server` executables.
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			if de.IsDir() {
				continue
			}
			rawName := de.Name()
			base := stripExeExt(rawName)
			lower := strings.ToLower(base)
			if claimedBins[lower] || redundantACPWrappers[lower] {
				continue
			}
			slug := acpSlugFromBinary(lower)
			if slug == "" {
				continue
			}
			pid := agent.Provider(slug)
			if !pid.Valid() || seenID[pid] {
				continue
			}
			fullPath := filepath.Join(dir, rawName)
			if !isExecutableFile(fullPath) {
				continue
			}
			seenID[pid] = true
			claimedBins[lower] = true
			found = append(found, agent.ProviderInfo{
				ID:        pid,
				Name:      agent.ProviderDisplayName(pid),
				Protocol:  agent.ProtocolACP,
				Binary:    fullPath,
				Args:      []string{},
				AccentHex: "#8B5CF6",
				AutoFound: true,
				Enabled:   true,
			})
		}
	}

	sort.Slice(found, func(i, j int) bool { return found[i].ID < found[j].ID })
	return found
}

// ResolveExecutable resolves bin (either an absolute path or a command name on PATH).
func ResolveExecutable(bin string, env []string) string {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		return ""
	}
	if filepath.IsAbs(bin) {
		if isExecutableFile(bin) {
			return filepath.Clean(bin)
		}
		return ""
	}
	dirs := searchDirs(Options{Env: env})
	return findExecutableInDirs(bin, dirs)
}

// ErrProbeFailed is returned when a CLI's `--help` did not answer: it timed
// out, or could not run and said nothing. Its protocol is then unknown, and
// it must not be taken for a CLI that takes the prompt as its argument.
var ErrProbeFailed = errors.New("discovery: the agent's --help did not answer")

// ProbeBinary inspects `<binPath> --help` (bounded to probeTimeout) and infers
// the richest wire protocol the CLI supports: ACP > Claude stream-json > CLI
// prompt. A help that timed out, or failed without any output, tells nothing:
// it returns ErrProbeFailed rather than a guess. A help that exits non-zero
// but prints its text, as many CLIs' do, still counts.
func ProbeBinary(ctx context.Context, binPath string, env []string) (agent.Protocol, []string, error) {
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, binPath, "--help")
	if len(env) > 0 {
		cmd.Env = env
	}
	// A child the CLI left running may hold its output open: stop waiting
	// for it soon after the CLI itself was stopped.
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if pctx.Err() != nil {
		return agent.ProtocolAuto, nil, fmt.Errorf("%w: %s: %v", ErrProbeFailed, filepath.Base(binPath), pctx.Err())
	}
	if err != nil && strings.TrimSpace(string(out)) == "" {
		return agent.ProtocolAuto, nil, fmt.Errorf("%w: %s: %v", ErrProbeFailed, filepath.Base(binPath), err)
	}
	proto, args := InferProtocolFromHelp(string(out))
	return proto, args, nil
}

// Drivable reports whether proto is a protocol an agent can be driven with:
// one a probe or the user settled, not ProtocolAuto awaiting a probe.
func Drivable(proto agent.Protocol) bool {
	switch proto {
	case agent.ProtocolACP, agent.ProtocolClaude, agent.ProtocolCLI:
		return true
	}
	return false
}

func clonePermissionArgs(in map[agent.Permission][]string) map[agent.Permission][]string {
	if in == nil {
		return nil
	}
	out := make(map[agent.Permission][]string, len(in))
	for p, args := range in {
		out[p] = slices.Clone(args)
	}
	return out
}

var (
	acpSubcommandRE = regexp.MustCompile(`(?m)^\s+acp(\s|,|$)`)
	shortPromptRE   = regexp.MustCompile(`(?m)(^|\s)-p([,\s=]|$)`)
)

// InferProtocolFromHelp classifies a CLI's wire protocol from its `--help` text.
func InferProtocolFromHelp(help string) (agent.Protocol, []string) {
	low := strings.ToLower(help)
	switch {
	case strings.Contains(low, "--experimental-acp"):
		return agent.ProtocolACP, []string{"--experimental-acp"}
	case strings.Contains(low, "--acp"):
		return agent.ProtocolACP, []string{"--acp"}
	case acpSubcommandRE.MatchString(low):
		return agent.ProtocolACP, []string{"acp"}
	case strings.Contains(low, "--output-format") && strings.Contains(low, "stream-json") && strings.Contains(low, "--input-format"):
		return agent.ProtocolClaude, nil
	case strings.Contains(low, "--prompt"):
		return agent.ProtocolCLI, []string{"--prompt"}
	case shortPromptRE.MatchString(low):
		return agent.ProtocolCLI, []string{"-p"}
	default:
		return agent.ProtocolCLI, nil
	}
}

func acpSlugFromBinary(lower string) string {
	for _, suf := range []string{"-acp-server", "-acp"} {
		if base, ok := strings.CutSuffix(lower, suf); ok && base != "" {
			return base
		}
	}
	return ""
}

func searchDirs(opts Options) []string {
	var raw []string
	if !opts.OnlyExtraDirs {
		pathVal := envValue(opts.Env, "PATH")
		if pathVal == "" {
			pathVal = os.Getenv("PATH")
		}
		if pathVal != "" {
			raw = append(raw, filepath.SplitList(pathVal)...)
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			raw = append(raw,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, ".npm-global", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, ".cargo", "bin"),
			)
		}
		if runtime.GOOS != "windows" {
			raw = append(raw, "/opt/homebrew/bin", "/usr/local/bin")
		}
	}
	raw = append(raw, opts.ExtraDirs...)

	seen := map[string]bool{}
	var out []string
	for _, d := range raw {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		clean := filepath.Clean(d)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if runtime.GOOS == "windows" {
			if len(kv) >= len(prefix) && strings.EqualFold(kv[:len(prefix)], prefix) {
				return kv[len(prefix):]
			}
		} else if strings.HasPrefix(kv, prefix) {
			return kv[len(prefix):]
		}
	}
	return ""
}

func findExecutableInDirs(name string, dirs []string) string {
	cands := []string{name}
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		cands = []string{name + ".exe", name + ".cmd", name + ".bat", name}
	}
	for _, dir := range dirs {
		for _, c := range cands {
			p := filepath.Join(dir, c)
			if isExecutableFile(p) {
				return p
			}
		}
	}
	return ""
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".exe", ".cmd", ".bat", ".com":
			return true
		default:
			return false
		}
	}
	return info.Mode().Perm()&0o111 != 0
}

func stripExeExt(name string) string {
	if runtime.GOOS != "windows" {
		return name
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".exe", ".cmd", ".bat", ".com":
		return name[:len(name)-len(ext)]
	default:
		return name
	}
}
