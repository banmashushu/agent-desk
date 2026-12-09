package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agent-desk/internal/config"
)

const memoryPolishTimeout = 20 * time.Second

func (e *engine) refineMemoryDraft(ctx context.Context, entry config.MemoryEntry) (config.MemoryEntry, error) {
	return refineMemoryDraftWith(ctx, entry, func(c context.Context, prompt string) (string, error) {
		return runLightweightAIPrompt(c, e.tools, e.env, prompt)
	})
}

func refineMemoryDraftWith(
	ctx context.Context,
	entry config.MemoryEntry,
	runPrompt func(ctx context.Context, prompt string) (string, error),
) (config.MemoryEntry, error) {
	if runPrompt == nil {
		return entry, fmt.Errorf("AI polish runner is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, memoryPolishTimeout)
	defer cancel()

	raw, err := runPrompt(runCtx, buildMemoryPolishPrompt(entry))
	if err != nil {
		return entry, err
	}
	return applyPolishedMemoryJSON(entry, raw)
}

func buildMemoryPolishPrompt(entry config.MemoryEntry) string {
	paths := strings.Join(entry.Paths, ", ")
	if paths == "" {
		paths = "(none)"
	}
	tags := strings.Join(entry.Tags, ", ")
	if tags == "" {
		tags = "(none)"
	}
	return fmt.Sprintf(
		"You are distilling a raw auto-captured draft into a high-signal, reusable engineering rule for a project knowledge base.\n"+
			"Future AI coding agents receive this rule in a tight L0/L1 prompt budget, so maximize signal density and eliminate session noise.\n\n"+
			"Strict requirements:\n"+
			"- Do NOT run any tools, shell commands, or file reads.\n"+
			"- Respond with ONLY a single valid JSON object (no markdown fences, no commentary) matching:\n"+
			`  {"title":"<= 40 chars specific actionable title","category":"pitfall|build|architecture|convention","content":"2-4 short lines (<= 320 chars) covering Trigger/Scenario, Root Cause, and Concrete Rule/Command","tags":["2-4 short lowercase keywords"],"paths":["optional repo-relative globs like internal/view/**"]}`+"\n"+
			"- Strip ephemeral session chatter: commit SHAs, CI run IDs, timestamps, temp paths (/tmp, /var/folders), and status lines (e.g. 'all tests passed', 'CI green').\n"+
			"- Keep concrete project commands, flags, env vars, symbol/API names, exact error cues, and repo-relative paths.\n"+
			"- Write direct imperative guidance; do NOT repeat the title inside content; do NOT use markdown headings or fenced code blocks.\n"+
			"- Language: match the primary language of the draft (Simplified Chinese if the draft contains Chinese, otherwise English).\n\n"+
			"Current Category: %s\n"+
			"Current Title: %s\n"+
			"Current Paths: %s\n"+
			"Current Tags: %s\n"+
			"Raw Content:\n%s",
		entry.Category,
		smartTruncate(entry.Title, 140),
		paths,
		tags,
		smartTruncate(entry.Content, 1600),
	)
}

func applyPolishedMemoryJSON(entry config.MemoryEntry, raw string) (config.MemoryEntry, error) {
	cleaned := extractJSONObject(raw)
	if cleaned == "" {
		return entry, fmt.Errorf("AI response did not contain a JSON object")
	}
	var parsed struct {
		Title    string   `json:"title"`
		Category string   `json:"category"`
		Content  string   `json:"content"`
		Tags     []string `json:"tags"`
		Paths    []string `json:"paths"`
	}
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return entry, fmt.Errorf("parse AI polished draft: %w", err)
	}
	title := strings.TrimSpace(parsed.Title)
	content := strings.TrimSpace(parsed.Content)
	if title == "" || content == "" {
		return entry, fmt.Errorf("AI polished draft returned empty title or content")
	}
	out := entry
	out.Title = smartTruncate(cleanMarkdownInline(title), maxDraftTitleRunes)
	out.Content = content
	switch config.MemoryCategory(strings.ToLower(strings.TrimSpace(parsed.Category))) {
	case config.MemoryCategoryPitfall:
		out.Category = config.MemoryCategoryPitfall
	case config.MemoryCategoryArchitecture:
		out.Category = config.MemoryCategoryArchitecture
	case config.MemoryCategoryBuildTest:
		out.Category = config.MemoryCategoryBuildTest
	case config.MemoryCategoryConvention:
		out.Category = config.MemoryCategoryConvention
	}
	if tags := normalizePolishedTags(parsed.Tags); len(tags) > 0 {
		out.Tags = tags
	}
	if paths := normalizePolishedPaths(parsed.Paths); len(paths) > 0 {
		out.Paths = paths
	}
	return out, nil
}

func normalizePolishedTags(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, min(len(raw), 5))
	for _, t := range raw {
		t = strings.TrimLeft(strings.ToLower(strings.TrimSpace(t)), "#")
		if t == "" || len([]rune(t)) > 28 || strings.ContainsAny(t, "\n\r\t") {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

func normalizePolishedPaths(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, min(len(raw), 4))
	for _, p := range raw {
		p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
		p = strings.TrimPrefix(p, "./")
		if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "..") || strings.ContainsAny(p, " \t\n\r") {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
		if len(out) >= 4 {
			break
		}
	}
	return out
}

func extractJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return ""
	}
	return s[start : end+1]
}
