package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"agent-desk/internal/agent"
	"agent-desk/internal/jsonrpc"
)

// Send starts a turn, or steers the running one: Codex adds the text to the
// turn in progress.
func (t *thread) Send(ctx context.Context, text string) error {
	return t.SendFiles(ctx, text, nil)
}

// SendFiles sends text with attached files: Codex sees the images, resolves
// @file mentions and $skill references into native inputs, and reads any
// remaining files itself.
func (t *thread) SendFiles(ctx context.Context, text string, files []string) error {
	t.mu.Lock()
	closed, running, cwd, skillsFn := t.closed, t.turnID, t.cwd, t.skills
	t.mu.Unlock()
	if closed {
		return agent.ErrClosed
	}
	var skills []agent.Skill
	if skillsFn != nil && strings.Contains(text, "$") {
		skills = skillsFn(cwd)
	}
	input := userInputFor(cwd, text, files, skills)
	if running != "" {
		err := t.client.call(ctx, "turn/steer", map[string]any{
			"threadId": t.id, "expectedTurnId": running, "input": input,
		}, nil)
		var rpcErr *jsonrpc.Error
		if err == nil || !errors.As(err, &rpcErr) {
			return err
		}
		// The turn ended before the steer arrived: start a new one.
	}
	t.mu.Lock()
	t.compacting, t.stopCompact = false, false // what starts now is the user's turn
	t.mu.Unlock()
	var res struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := t.client.call(ctx, "turn/start", t.turnParams(input), &res); err != nil {
		return err
	}
	t.mu.Lock()
	if res.Turn.ID != "" && res.Turn.ID != t.endedTurn {
		t.turnID = res.Turn.ID
	}
	t.mu.Unlock()
	return nil
}

// userInput is a message as Codex takes it: its images, then its text,
// which lists the other files.
func userInput(text string, files []string) []map[string]any {
	return userInputFor("", text, files, nil)
}

func userInputFor(cwd, text string, files []string, skills []agent.Skill) []map[string]any {
	images, others := agent.SplitImages(files, 0)
	mentions := extractMentions(cwd, text)
	usedSkills := extractSkills(text, skills)
	input := make([]map[string]any, 0, len(images)+len(mentions)+len(usedSkills)+1)
	for _, p := range images {
		input = append(input, map[string]any{"type": "localImage", "path": p})
	}
	for _, m := range mentions {
		input = append(input, map[string]any{"type": "mention", "name": m.name, "path": m.path})
	}
	for _, s := range usedSkills {
		input = append(input, map[string]any{"type": "skill", "name": s.Name, "path": s.Path})
	}
	if text = agent.WithFiles(text, others); text != "" || len(input) == 0 {
		input = append(input, map[string]any{"type": "text", "text": text, "text_elements": []any{}})
	}
	return input
}

type fileMention struct{ name, path string }

// extractMentions finds @rel/path references in text that resolve to existing
// files inside cwd.
func extractMentions(cwd, text string) []fileMention {
	if cwd == "" || !strings.Contains(text, "@") {
		return nil
	}
	cleanCwd := filepath.Clean(cwd)
	seen := map[string]bool{}
	var out []fileMention
	for _, tok := range splitTokens(text) {
		if !strings.HasPrefix(tok, "@") || len(tok) < 2 {
			continue
		}
		raw := strings.TrimRight(tok[1:], ",.;:!?)]}\"'")
		if raw == "" || filepath.IsAbs(raw) {
			continue
		}
		abs := filepath.Clean(filepath.Join(cleanCwd, filepath.FromSlash(raw)))
		if !withinDir(cleanCwd, abs) || abs == cleanCwd || seen[abs] {
			continue
		}
		if _, err := os.Stat(abs); err != nil {
			continue
		}
		seen[abs] = true
		out = append(out, fileMention{name: filepath.Base(abs), path: abs})
	}
	return out
}

// extractSkills matches $skill-name tokens in text against skills that have a
// SKILL.md path on disk.
func extractSkills(text string, skills []agent.Skill) []agent.Skill {
	if len(skills) == 0 || !strings.Contains(text, "$") {
		return nil
	}
	byName := make(map[string]agent.Skill, len(skills))
	for _, s := range skills {
		if s.Name != "" && s.Path != "" {
			byName[strings.ToLower(s.Name)] = s
		}
	}
	seen := map[string]bool{}
	var out []agent.Skill
	for _, tok := range splitTokens(text) {
		if !strings.HasPrefix(tok, "$") || len(tok) < 2 {
			continue
		}
		name := strings.ToLower(strings.TrimRight(tok[1:], ",.;:!?)]}\"'"))
		if seen[name] {
			continue
		}
		if s, ok := byName[name]; ok {
			seen[name] = true
			out = append(out, s)
		}
	}
	return out
}

func splitTokens(text string) []string {
	return strings.FieldsFunc(text, unicode.IsSpace)
}

// withinDir reports whether target is base or inside base.
func withinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
