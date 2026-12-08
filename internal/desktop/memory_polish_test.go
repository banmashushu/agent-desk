package desktop

import (
	"context"
	"errors"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

func TestRefineMemoryDraftParsesStructuredJSONAndPreservesMetadata(t *testing.T) {
	rawDraft := config.MemoryEntry{
		ID:          "draft-1",
		Project:     "/repo/agent-desk",
		Scope:       config.MemoryScopeProject,
		Status:      config.MemoryStatusDraft,
		Category:    config.MemoryCategoryBuildTest,
		Title:       "go test: --- FAIL: TestEngineWiresOrchestration",
		Content:     "Failed: `CGO_ENABLED=0 go test ./...`\nError: access = <nil>\nSucceeded with: `GOPROXY=off CGO_ENABLED=0 go test ./...`",
		Paths:       []string{"internal/desktop/**"},
		Tags:        []string{"go", "desktop"},
		Fingerprint: "fp-123",
	}

	polished, err := refineMemoryDraftWith(context.Background(), rawDraft, func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "TestEngineWiresOrchestration") {
			t.Fatalf("prompt missing raw draft content:\n%s", prompt)
		}
		return "```json\n{\"title\":\"离线跑 desktop 测试需加 GOPROXY=off\",\"category\":\"build\",\"content\":\"场景：执行 desktop 单元测试时。\\n根因：受限环境访问公网模块代理失败。\\n规范：统一使用 GOPROXY=off CGO_ENABLED=0 go test ./...\"}\n```", nil
	})
	if err != nil {
		t.Fatalf("refineMemoryDraftWith error: %v", err)
	}
	if polished.ID != "draft-1" || polished.Project != "/repo/agent-desk" || polished.Fingerprint != "fp-123" {
		t.Fatalf("metadata not preserved: %+v", polished)
	}
	if polished.Title != "离线跑 desktop 测试需加 GOPROXY=off" {
		t.Fatalf("Title = %q", polished.Title)
	}
	if polished.Category != config.MemoryCategoryBuildTest {
		t.Fatalf("Category = %q, want build", polished.Category)
	}
	if !strings.Contains(polished.Content, "GOPROXY=off") {
		t.Fatalf("unexpected polished Content: %q", polished.Content)
	}
}

func TestRefineMemoryDraftRejectsBadJSON(t *testing.T) {
	entry := config.MemoryEntry{ID: "d1", Title: "raw", Content: "raw"}
	if _, err := refineMemoryDraftWith(context.Background(), entry, func(_ context.Context, _ string) (string, error) {
		return "not json at all", nil
	}); err == nil {
		t.Fatal("expected error for non-JSON AI response")
	}
}

func TestAutoTitlerRetitleSessionOnDemandAndFallback(t *testing.T) {
	fs := &fakeTitleSessions{
		snaps: []agent.Snapshot{
			{
				ID:     "old-1",
				Title:  "https://chowbus.atlassian.net/browse/POS-60536",
				Status: agent.StatusDone,
				Items: []agent.Item{
					{Kind: agent.ItemUser, Text: "https://chowbus.atlassian.net/browse/POS-60536"},
					{Kind: agent.ItemAgent, Text: "查到小费同步接口返回 403，原因是门店权限未配置。"},
				},
			},
			{
				ID:     "old-2",
				Title:  "https://gendo.chowbus.com/#/workorder/88123",
				Status: agent.StatusDone,
				Items: []agent.Item{
					{Kind: agent.ItemUser, Text: "https://gendo.chowbus.com/#/workorder/88123"},
				},
			},
		},
		renamed: make(chan string, 4),
	}

	titler := newAutoTitler(context.Background(), fs, nil, nil, nil)
	titler.summarize = func(_ context.Context, userPrompt, _ string) (string, error) {
		if strings.Contains(userPrompt, "POS-60536") {
			return "POS-60536 小费同步 403 排查", nil
		}
		return "", errors.New("cli offline")
	}

	got1, err := titler.RetitleSession(context.Background(), "old-1")
	if err != nil || got1 != "POS-60536 小费同步 403 排查" {
		t.Fatalf("RetitleSession(old-1) = %q, %v", got1, err)
	}
	if fs.Sessions()[0].Title != got1 {
		t.Fatalf("session old-1 title = %q, want %q", fs.Sessions()[0].Title, got1)
	}

	// When AI CLI fails on a raw URL title, falls back cleanly to compact URL title.
	got2, err := titler.RetitleSession(context.Background(), "old-2")
	if err != nil || got2 != "gendo · workorder/88123" {
		t.Fatalf("RetitleSession(old-2) fallback = %q, %v", got2, err)
	}
}
