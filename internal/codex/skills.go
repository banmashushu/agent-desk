package codex

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"agent-desk/internal/agent"
)

type wireSkill struct {
	Name             string  `json:"name"`
	Description      string  `json:"description"`
	ShortDescription *string `json:"shortDescription"`
	Path             string  `json:"path"`
	Scope            string  `json:"scope"`
	Enabled          bool    `json:"enabled"`
	Interface        *struct {
		ShortDescription *string `json:"shortDescription"`
	} `json:"interface"`
}

// Skills lists Codex skills available for cwd: queried from the running app
// server via skills/list and merged with local SKILL.md directories on disk.
func (d *Driver) Skills(ctx context.Context, cwd string) ([]agent.Skill, error) {
	disk := scanCodexDiskSkills(cwd)
	var live []agent.Skill
	if c, err := d.client(ctx); err == nil && c != nil {
		params := map[string]any{}
		if cwd != "" {
			params["cwds"] = []string{cwd}
		}
		var res struct {
			Data []struct {
				Cwd    string      `json:"cwd"`
				Skills []wireSkill `json:"skills"`
			} `json:"data"`
		}
		if err := c.call(ctx, "skills/list", params, &res); err == nil {
			for _, entry := range res.Data {
				for _, ws := range entry.Skills {
					if !ws.Enabled || ws.Name == "" {
						continue
					}
					desc := ws.Description
					if ws.Interface != nil && ws.Interface.ShortDescription != nil && *ws.Interface.ShortDescription != "" {
						desc = *ws.Interface.ShortDescription
					} else if ws.ShortDescription != nil && *ws.ShortDescription != "" {
						desc = *ws.ShortDescription
					}
					src := ws.Scope
					if src == "" {
						src = "codex"
					}
					live = append(live, agent.Skill{
						Name:        ws.Name,
						Description: desc,
						Path:        ws.Path,
						Source:      src,
					})
				}
			}
		}
	}
	merged := agent.MergeSkills(live, disk)
	d.rememberSkills(cwd, merged)
	return merged, nil
}

func scanCodexDiskSkills(cwd string) []agent.Skill {
	var dirs []agent.SkillDir
	if cwd != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(cwd, ".agents", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(cwd, ".agent", "skills"), Source: "project"},
			agent.SkillDir{Path: filepath.Join(cwd, ".codex", "skills"), Source: "project"},
		)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			agent.SkillDir{Path: filepath.Join(home, ".codex", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".agents", "skills"), Source: "user"},
			agent.SkillDir{Path: filepath.Join(home, ".agent", "skills"), Source: "user"},
		)
	}
	return agent.ScanSkillDirs(dirs...)
}

func (d *Driver) rememberSkills(cwd string, skills []agent.Skill) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.skillsByCwd == nil {
		d.skillsByCwd = map[string][]agent.Skill{}
	}
	d.skillsByCwd[filepath.Clean(cwd)] = slices.Clone(skills)
}

// cachedSkills returns the skills known for cwd, falling back to a quick
// disk scan so $skill tokens resolve even before Skills() was explicitly called.
func (d *Driver) cachedSkills(cwd string) []agent.Skill {
	key := filepath.Clean(cwd)
	d.mu.Lock()
	list, ok := d.skillsByCwd[key]
	d.mu.Unlock()
	if ok {
		return slices.Clone(list)
	}
	return scanCodexDiskSkills(cwd)
}
