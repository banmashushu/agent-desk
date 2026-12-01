package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"agent-desk/internal/agent"
)

const maxSkillPromptDescRunes = 240

type wireCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	ArgumentHint string `json:"argumentHint"`
	Builtin      bool   `json:"builtin"`
}

func listSkills(cmds []wireCommand) []agent.Skill {
	out := make([]agent.Skill, 0, len(cmds))
	for _, c := range cmds {
		if c.Name == "" {
			continue
		}
		src := "claude"
		if c.Builtin {
			src = "builtin"
		}
		out = append(out, agent.Skill{
			Name:        c.Name,
			Description: c.Description,
			Hint:        c.ArgumentHint,
			Source:      src,
		})
	}
	return out
}

// Skills returns skills and commands available for a Claude session in cwd:
// live commands reported by Claude Code's initialize handshake merged with
// project and user SKILL.md / command files on disk.
func (d *Driver) Skills(_ context.Context, cwd string) ([]agent.Skill, error) {
	d.mu.Lock()
	live := slices.Clone(d.skills)
	d.mu.Unlock()
	disk := scanClaudeDiskSkills(cwd)
	return agent.MergeSkills(disk, live), nil
}

func scanClaudeDiskSkills(cwd string) []agent.Skill {
	var dirs []agent.SkillDir
	if cwd != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(cwd, ".claude", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(cwd, ".agents", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(cwd, ".agent", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(cwd, ".claude", "commands"), Source: "project", Flat: true},
		)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(home, ".claude", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".agents", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".agent", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".claude", "commands"), Source: "user", Flat: true},
		)
	}
	return agent.ScanSkillDirs(dirs...)
}

// extraAgentSkills returns skills located in .agents/skills and .agent/skills
// (project and user) that Claude Code does not natively load from .claude/,
// along with user-level directories outside cwd to expose via --add-dir.
func extraAgentSkills(cwd string) (skills []agent.Skill, addDirs []string) {
	var nativeDirs, extraDirs []agent.SkillDir
	var userDirs []string
	if cwd != "" {
		nativeDirs = append(nativeDirs,
			agent.SkillDir{Path: filepath.Join(cwd, ".claude", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(cwd, ".claude", "commands"), Source: "project", Flat: true},
		)
		extraDirs = append(extraDirs,
			agent.SkillDir{Path: filepath.Join(cwd, ".agents", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(cwd, ".agent", "skills"), Source: "project"},
		)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		nativeDirs = append(nativeDirs,
			agent.SkillDir{Path: filepath.Join(home, ".claude", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".claude", "commands"), Source: "user", Flat: true},
		)
		userAgents := filepath.Join(home, ".agents", "skills")
		userAgent := filepath.Join(home, ".agent", "skills")
		extraDirs = append(extraDirs,
			agent.SkillDir{Path: userAgents, Source: "user"},
			agent.SkillDir{Path: userAgent, Source: "user"},
		)
		userDirs = append(userDirs, userAgents, userAgent)
	}
	native := agent.ScanSkillDirs(nativeDirs...)
	nativeSeen := make(map[string]bool, len(native))
	for _, sk := range native {
		nativeSeen[strings.ToLower(sk.Name)] = true
	}
	for _, sk := range agent.ScanSkillDirs(extraDirs...) {
		if nativeSeen[strings.ToLower(sk.Name)] {
			continue
		}
		skills = append(skills, sk)
	}
	if len(skills) == 0 {
		return nil, nil
	}
	for _, dir := range userDirs {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			for _, sk := range skills {
				if strings.HasPrefix(sk.Path, dir+string(filepath.Separator)) {
					addDirs = append(addDirs, dir)
					break
				}
			}
		}
	}
	return skills, addDirs
}

// formatExtraSkillsPrompt builds a concise --append-system-prompt block so
// Claude Code knows about .agents/skills and .agent/skills just like Codex
// and Antigravity do.
func formatExtraSkillsPrompt(skills []agent.Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Additional skills from .agents/skills and .agent/skills (available alongside .claude/skills):\n")
	b.WriteString("When a skill matches the user's request or is invoked with $<name> or /<name>, read its SKILL.md file first and follow its instructions.\n")
	for _, sk := range skills {
		desc := strings.Join(strings.Fields(sk.Description), " ")
		if r := []rune(desc); len(r) > maxSkillPromptDescRunes {
			desc = string(r[:maxSkillPromptDescRunes]) + "…"
		}
		if desc != "" {
			fmt.Fprintf(&b, "- %s (%s): %s\n", sk.Name, sk.Path, desc)
		} else {
			fmt.Fprintf(&b, "- %s (%s)\n", sk.Name, sk.Path)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// rewriteExtraSkillInvocation turns a leading /<name> or $<name> targeting a
// non-native .agents/.agent skill into an explicit instruction to read its
// SKILL.md, avoiding Claude Code's "Unknown slash command" rejection.
func rewriteExtraSkillInvocation(text string, extra, native []agent.Skill) string {
	if len(extra) == 0 {
		return text
	}
	trimmed := strings.TrimSpace(text)
	if len(trimmed) < 2 || (trimmed[0] != '/' && trimmed[0] != '$') {
		return text
	}
	end := strings.IndexFunc(trimmed[1:], unicode.IsSpace)
	var name, rest string
	if end < 0 {
		name = trimmed[1:]
	} else {
		name = trimmed[1 : 1+end]
		rest = strings.TrimSpace(trimmed[1+end:])
	}
	if name == "" {
		return text
	}
	lower := strings.ToLower(name)
	for _, sk := range native {
		if strings.ToLower(sk.Name) == lower {
			return text
		}
	}
	for _, sk := range extra {
		if strings.ToLower(sk.Name) == lower && sk.Path != "" {
			if rest != "" {
				return fmt.Sprintf("Use the %q skill: read its instructions at %s first and follow them for the request below.\n\n%s", sk.Name, sk.Path, rest)
			}
			return fmt.Sprintf("Use the %q skill: read its instructions at %s first and follow them.", sk.Name, sk.Path)
		}
	}
	return text
}

func (d *Driver) rememberSkills(skills []agent.Skill) {
	if len(skills) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.skills = slices.Clone(skills)
}
