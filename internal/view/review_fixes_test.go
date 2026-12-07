package view

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
)

func TestStrictPermissionWithinNeverWidens(t *testing.T) {
	// Register a CLI-only custom agent that only enforces PermissionAuto.
	autoOnly := agent.Provider("test-auto-only-cli")
	agent.RegisterProviderInfo(agent.ProviderInfo{
		ID:       autoOnly,
		Name:     "AutoOnly",
		Protocol: agent.ProtocolCLI,
	})
	t.Cleanup(func() { agent.UnregisterProviderInfo(autoOnly) })

	if _, err := strictPermissionWithin(autoOnly, agent.PermissionPlan); !errors.Is(err, agent.ErrPermissionUnsupported) {
		t.Fatalf("strictPermissionWithin(autoOnly, plan) err = %v, want ErrPermissionUnsupported", err)
	}
	if _, err := strictPermissionWithin(autoOnly, agent.PermissionAsk); !errors.Is(err, agent.ErrPermissionUnsupported) {
		t.Fatalf("strictPermissionWithin(autoOnly, ask) err = %v, want ErrPermissionUnsupported", err)
	}
	perm, err := strictPermissionWithin(agent.Claude, agent.PermissionPlan)
	if err != nil || perm != agent.PermissionPlan {
		t.Fatalf("strictPermissionWithin(claude, plan) = (%q, %v), want (plan, nil)", perm, err)
	}
}

func TestTargetTranslationLangIgnoresCodeBlocks(t *testing.T) {
	// Chinese explanation with a large English Go code block should still be
	// recognized as Chinese and target English.
	msg := "这里修复了并发锁的问题：\n```go\nfunc processRequests(ctx context.Context, handler http.HandlerFunc) error {\n\tfor i := 0; i < 100; i++ {\n\t\tfmt.Println(\"processing request identifier\", i)\n\t}\n\treturn nil\n}\n```"
	if got := targetTranslationLang(msg); got != "English" {
		t.Fatalf("targetTranslationLang(Chinese+code) = %q, want English", got)
	}
	en := "This fixes the race condition in the worker pool."
	if got := targetTranslationLang(en); got != "中文" {
		t.Fatalf("targetTranslationLang(English) = %q, want 中文", got)
	}
}

func TestReplyTranslationStreamsAndArchivesOnDone(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	tt := newTester(t, m)

	snaps := core.Sessions()
	snaps[0].Items = append(snaps[0].Items, agent.Item{
		ID:   "msg-1",
		Kind: agent.ItemAgent,
		Text: "The build succeeded without warnings.",
	})
	core.replace(snaps)
	m.Refresh()
	tt.Frame()

	key := rowKey(snaps[0].ID, "msg-1")
	m.toggleReplyTranslation(snaps[0], key, "The build succeeded without warnings.")
	tt.Frame()

	tr := m.replyTranslations[key]
	if tr == nil || tr.sessionID == "" {
		t.Fatalf("expected ephemeral translation session, got %+v", tr)
	}
	trSessID := tr.sessionID

	// 1. Partial streaming output while session is still working: must update
	// text AND keep tr.loading == true (not prematurely frozen or archived).
	all := core.Sessions()
	for i := range all {
		if all[i].ID == trSessID {
			all[i].Status = agent.StatusWorking
			all[i].Live = &agent.Item{ID: "tr-live", Kind: agent.ItemAgent, Text: "构建成功"}
		}
	}
	core.replace(all)
	m.Refresh()
	tt.Frame()
	if tr.text != "构建成功" || !tr.loading {
		t.Fatalf("during streaming: text=%q loading=%v, want (构建成功, true)", tr.text, tr.loading)
	}

	// 2. Final output once session finishes: updates to final text, clears
	// loading, and archives the ephemeral translation session.
	all = core.Sessions()
	for i := range all {
		if all[i].ID == trSessID {
			all[i].Status = agent.StatusDone
			all[i].Live = nil
			all[i].Items = append(all[i].Items, agent.Item{ID: "tr-final", Kind: agent.ItemAgent, Text: "构建成功，没有任何警告。"})
		}
	}
	core.replace(all)
	m.Refresh()
	tt.Frame()
	if tr.text != "构建成功，没有任何警告。" || tr.loading || tr.sessionID != "" {
		t.Fatalf("after completion: text=%q loading=%v sessionID=%q", tr.text, tr.loading, tr.sessionID)
	}
	if _, stillPresent := m.session(trSessID); stillPresent {
		t.Fatalf("expected ephemeral translation session %q to be archived", trSessID)
	}
}

func TestProjectAndAccountEnvInjectedIntoNewSession(t *testing.T) {
	core := newFakeCore()
	m := NewModel(core)
	accts := config.NewMemoryAccountsStore()
	if _, err := accts.Save(config.Account{
		Name:      "Corp",
		Provider:  agent.Claude,
		ConfigDir: "/tmp/claude-corp",
		ExtraEnv:  []string{"CUSTOM_TOKEN=abc"},
	}); err != nil {
		t.Fatalf("save account: %v", err)
	}
	m.SetAccountsStore(accts)

	env, _ := m.projectAndAccountEnv(t.TempDir(), agent.Claude)
	if !slices.Contains(env, "CLAUDE_CONFIG_DIR=/tmp/claude-corp") || !slices.Contains(env, "CUSTOM_TOKEN=abc") {
		t.Fatalf("projectAndAccountEnv = %v, want account overrides", env)
	}
	// Ensure empty thinking items inside a tool group don't panic or produce empty steps.
	snaps := core.Sessions()
	snaps[0].Items = append(snaps[0].Items,
		agent.Item{ID: "th-empty", Kind: agent.ItemThinking, Text: "   "},
		agent.Item{ID: "tl-1", Kind: agent.ItemTool, Title: "read file"},
		agent.Item{ID: "tl-2", Kind: agent.ItemTool, Title: "run tests"},
	)
	entries := buildTranscriptEntries(snaps[0])
	for _, e := range entries {
		for _, it := range e.tools {
			if it.Kind == agent.ItemThinking && strings.TrimSpace(it.Text) == "" {
				t.Fatalf("empty thinking item leaked into transcript entry: %+v", it)
			}
		}
	}
}
