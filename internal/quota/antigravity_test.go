package quota

import (
	"context"
	"testing"

	"agent-desk/internal/agent"
)

func TestCodexBarAntigravityQuotaAndService(t *testing.T) {
	raw := `[{"provider":"antigravity","usage":{"loginMethod":"Google AI Ultra","primary":{"usedPercent":3.1,"windowMinutes":300},"extraRateWindows":[
		{"title":"Gemini 5-hour","window":{"usedPercent":3.1,"windowMinutes":300,"resetsAt":"2026-11-30T12:34:52Z"}},
		{"title":"Gemini weekly","window":{"usedPercent":2.5,"windowMinutes":10080,"resetsAt":"2026-12-07T02:34:52Z"}},
		{"title":"Claude/GPT 5-hour","window":{"usedPercent":0,"windowMinutes":300}},
		{"title":"Claude/GPT weekly","window":{"usedPercent":12,"windowMinutes":10080}}
	]}}]`

	var gotArgs []string
	cb := CodexBar{
		Path:     "/fake/CodexBarCLI",
		Provider: "antigravity",
		Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			gotArgs = args
			return []byte(raw), nil
		},
	}

	svc := NewService(Options{Antigravity: cb})
	svc.Refresh(context.Background())

	snaps := svc.Snapshots()
	if len(snaps) != 3 || snaps[2].Provider != agent.Antigravity {
		t.Fatalf("snapshots = %+v", snaps)
	}
	ag := snaps[2]
	if !ag.Available || ag.Plan != "Google AI Ultra" || len(ag.Windows) != 4 {
		t.Fatalf("antigravity quota = %+v (args=%v)", ag, gotArgs)
	}
	if ag.Windows[0].Label != "Gemini" || ag.Windows[0].Kind != FiveHour || ag.Windows[2].Label != "Claude/GPT" || ag.Windows[3].Kind != Weekly {
		t.Fatalf("windows = %+v", ag.Windows)
	}
}
