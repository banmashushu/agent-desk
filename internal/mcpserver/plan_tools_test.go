package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestUpdatePlanToolPolicyAndLifecycle(t *testing.T) {
	srv, err := Start(Options{
		SessionPolicy: func(sessionID string) SessionPolicy {
			switch sessionID {
			case "claude-sess":
				return SessionPolicy{PlanToolEnabled: true}
			case "claude-plan-sess":
				return SessionPolicy{PlanToolEnabled: true, PlanMode: true}
			default:
				return SessionPolicy{PlanToolEnabled: false}
			}
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	ctx := context.Background()

	// Non-Claude session must not see update_plan.
	codexSess := connectMCP(t, srv, "codex-sess")
	defer codexSess.Close()
	codexTools, err := codexSess.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools(codex): %v", err)
	}
	for _, tl := range codexTools.Tools {
		if tl.Name == "update_plan" {
			t.Fatal("update_plan should not be exposed when PlanToolEnabled is false")
		}
	}

	// Claude session sees update_plan and can initialize, advance, jump, and clear.
	claudeSess := connectMCP(t, srv, "claude-sess")
	defer claudeSess.Close()
	claudeTools, err := claudeSess.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools(claude): %v", err)
	}
	found := false
	for _, tl := range claudeTools.Tools {
		if tl.Name == "update_plan" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected update_plan tool for Claude session")
	}

	// Calling advance before initializing returns helpful guidance.
	res, err := claudeSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "update_plan",
		Arguments: map[string]any{"advance": true},
	})
	if err != nil {
		t.Fatalf("CallTool(advance empty): %v", err)
	}
	if got := resultText(res); !strings.Contains(got, "No active plan") {
		t.Fatalf("empty advance result = %q, want guidance", got)
	}

	// Establish a 3-step checklist.
	res, err = claudeSess.CallTool(ctx, &mcp.CallToolParams{
		Name: "update_plan",
		Arguments: map[string]any{
			"items": []map[string]any{
				{"content": "Inspect code", "status": "in_progress"},
				{"content": "Implement fix", "status": "pending"},
				{"content": "Run tests", "status": "pending"},
			},
		},
	})
	if err != nil {
		t.Fatalf("CallTool(items): %v", err)
	}
	if got := resultText(res); !strings.Contains(got, "0/3 done") || !strings.Contains(got, "1. Inspect code") {
		t.Fatalf("init result = %q", got)
	}

	// Advance moves step 1 -> done and step 2 -> in_progress.
	res, err = claudeSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "update_plan",
		Arguments: map[string]any{"advance": true},
	})
	if err != nil {
		t.Fatalf("CallTool(advance): %v", err)
	}
	if got := resultText(res); !strings.Contains(got, "1/3 done") || !strings.Contains(got, "2. Implement fix") {
		t.Fatalf("advance result = %q", got)
	}

	// Done/Start indices update steps directly.
	res, err = claudeSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "update_plan",
		Arguments: map[string]any{"done": []int{2, 3}},
	})
	if err != nil {
		t.Fatalf("CallTool(done): %v", err)
	}
	if got := resultText(res); !strings.Contains(got, "3/3 done") || !strings.Contains(got, "All steps completed") {
		t.Fatalf("done result = %q", got)
	}

	// Clear removes the checklist.
	res, err = claudeSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "update_plan",
		Arguments: map[string]any{"clear": true},
	})
	if err != nil {
		t.Fatalf("CallTool(clear): %v", err)
	}
	if got := resultText(res); !strings.Contains(got, "Plan cleared") {
		t.Fatalf("clear result = %q", got)
	}

	// PlanMode still allows update_plan (UI-only checklist, zero side effects).
	planSess := connectMCP(t, srv, "claude-plan-sess")
	defer planSess.Close()
	res, err = planSess.CallTool(ctx, &mcp.CallToolParams{
		Name: "update_plan",
		Arguments: map[string]any{
			"steps": []map[string]any{
				{"title": "Analyze architecture", "status": "in_progress"},
			},
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("update_plan in PlanMode failed: res=%+v err=%v", res, err)
	}
	if got := resultText(res); !strings.Contains(got, "0/1 done") {
		t.Fatalf("plan mode result = %q", got)
	}
}
