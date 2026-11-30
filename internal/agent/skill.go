package agent

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Skill is a reusable skill or agent-native command the user can invoke
// from the composer.
type Skill struct {
	Name        string
	Description string
	Hint        string
	// Path is the SKILL.md path on disk when known (used by Codex
	// SkillUserInput).
	Path string
	// Source labels where the skill came from: "project", "user",
	// "plugin", "builtin" or provider name.
	Source string
}

// SkillLister is a Driver that can list skills available for a working
// directory.
type SkillLister interface {
	Skills(ctx context.Context, cwd string) ([]Skill, error)
}

// SkillDir names a directory on disk that holds skills (subfolders with
// SKILL.md) or command markdown files.
type SkillDir struct {
	Path   string
	Source string
	// Flat reads *.md files directly in Path (as .claude/commands does)
	// instead of <name>/SKILL.md subdirectories.
	Flat bool
}

const maxSkillFrontmatter = 16 << 10

// ScanSkillDirs reads skills from dirs in priority order; earlier entries
// win on duplicate names. Missing directories are ignored.
func ScanSkillDirs(dirs ...SkillDir) []Skill {
	var out []Skill
	seen := map[string]int{}
	for _, d := range dirs {
		if d.Path == "" {
			continue
		}
		var found []Skill
		if d.Flat {
			found = scanFlatCommands(d.Path, d.Source)
		} else {
			found = scanSkillFolders(d.Path, d.Source)
		}
		for _, s := range found {
			key := strings.ToLower(s.Name)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = len(out)
			out = append(out, s)
		}
	}
	return out
}

// MergeSkills combines primary and secondary skill lists, deduplicating by
// case-insensitive name while filling in missing Path/Description/Hint from
// the other list.
func MergeSkills(primary, secondary []Skill) []Skill {
	out := make([]Skill, 0, len(primary)+len(secondary))
	idx := map[string]int{}
	add := func(s Skill) {
		if strings.TrimSpace(s.Name) == "" {
			return
		}
		key := strings.ToLower(s.Name)
		if i, ok := idx[key]; ok {
			if out[i].Path == "" {
				out[i].Path = s.Path
			}
			if out[i].Description == "" {
				out[i].Description = s.Description
			}
			if out[i].Hint == "" {
				out[i].Hint = s.Hint
			}
			return
		}
		idx[key] = len(out)
		out = append(out, s)
	}
	for _, s := range primary {
		add(s)
	}
	for _, s := range secondary {
		add(s)
	}
	slices.SortFunc(out, func(a, b Skill) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

func scanSkillFolders(dir, source string) []Skill {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Skill
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		skillPath := filepath.Join(dir, e.Name(), "SKILL.md")
		info, err := os.Stat(skillPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		name, desc := parseSkillMarkdown(skillPath, e.Name())
		out = append(out, Skill{Name: name, Description: desc, Path: skillPath, Source: source})
	}
	return out
}

func scanFlatCommands(dir, source string) []Skill {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Skill
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		base := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		name, desc := parseSkillMarkdown(path, base)
		out = append(out, Skill{Name: name, Description: desc, Path: path, Source: source})
	}
	return out
}

// parseSkillMarkdown reads YAML frontmatter (name, description) from a
// SKILL.md or command markdown file, falling back to fallbackName and the
// first non-heading line.
func parseSkillMarkdown(path, fallbackName string) (name, desc string) {
	name = fallbackName
	f, err := os.Open(path)
	if err != nil {
		return name, ""
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSkillFrontmatter))
	if err != nil {
		return name, ""
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			fm := text[4 : 4+end]
			for _, line := range strings.Split(fm, "\n") {
				if k, v, ok := strings.Cut(line, ":"); ok {
					k = strings.TrimSpace(k)
					v = strings.Trim(strings.TrimSpace(v), `"'`)
					switch k {
					case "name":
						if v != "" {
							name = v
						}
					case "description":
						if v != "" && v != "|" && v != ">" {
							desc = v
						}
					}
				}
			}
			return name, desc
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return name, line
	}
	return name, ""
}
