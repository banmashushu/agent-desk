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
	return fmt.Sprintf(
		"Distill the raw auto-captured engineering draft below into a clean, reusable project knowledge base rule.\n"+
			"Respond with ONLY a single JSON object (no surrounding prose) matching:\n"+
			`{"title":"concise actionable title (<= 48 chars)","category":"pitfall|build|architecture|convention","content":"concise structured rule covering: Scenario/Trigger, Root Cause, and Recommended Practice (3-6 short lines max)"}`+"\n"+
			"Language: match the primary language of the draft (use Simplified Chinese if the draft contains Chinese, otherwise English).\n\n"+
			"Current Category: %s\n"+
			"Current Title: %s\n"+
			"Paths: %s\n"+
			"Raw Content:\n%s",
		entry.Category,
		smartTruncate(entry.Title, 140),
		paths,
		smartTruncate(entry.Content, 1600),
	)
}

func applyPolishedMemoryJSON(entry config.MemoryEntry, raw string) (config.MemoryEntry, error) {
	cleaned := extractJSONObject(raw)
	if cleaned == "" {
		return entry, fmt.Errorf("AI response did not contain a JSON object")
	}
	var parsed struct {
		Title    string `json:"title"`
		Category string `json:"category"`
		Content  string `json:"content"`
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
	return out, nil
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
