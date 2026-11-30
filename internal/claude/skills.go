package claude

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"agent-desk/internal/agent"
)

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
			agent.SkillDir{Path: filepath.Join(cwd, ".claude", "commands"), Source: "project", Flat: true},
		)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(home, ".claude", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".agents", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".claude", "commands"), Source: "user", Flat: true},
		)
	}
	return agent.ScanSkillDirs(dirs...)
}

func (d *Driver) rememberSkills(skills []agent.Skill) {
	if len(skills) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.skills = slices.Clone(skills)
}
