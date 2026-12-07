package orchestrator

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestCreateAgentWithProfileAppliesProviderModelAndInstructions(t *testing.T) {
	f := newFake()
	f.snaps["root"] = agent.Snapshot{
		ID:         "root",
		Title:      "main task",
		Provider:   agent.Claude,
		Permission: agent.PermissionAuto,
		Cwd:        "/repo",
	}
	profiles := map[string]ProfileSpec{
		"profile:reviewer": {
			ID:           "profile:reviewer",
			Name:         "Code Reviewer",
			Provider:     agent.Codex,
			Model:        "gpt-5.3-codex",
			Permission:   agent.PermissionPlan,
			Instructions: "Stay strictly read-only and cite file:line.",
		},
	}
	resolve := func(q string) (ProfileSpec, bool) {
		if spec, ok := profiles[q]; ok {
			return spec, true
		}
		for _, spec := range profiles {
			if strings.EqualFold(spec.Name, q) {
				return spec, true
			}
		}
		return ProfileSpec{}, false
	}

	o := New(Options{
		Sessions:        f,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		After:           func(time.Duration, func()) {},
		ChildModel:      func(agent.Provider) string { return "default-child-model" },
		ProfileResolver: resolve,
	})

	// Resolve by case-insensitive Name, omitting req.Agent.
	res, err := o.CreateAgent("root", CreateRequest{
		Profile: "code reviewer",
		Prompt:  "Review internal/auth changes",
		Title:   "review",
	})
	if err != nil {
		t.Fatalf("CreateAgent with profile name: %v", err)
	}
	if res.Provider != agent.Codex {
		t.Fatalf("provider = %q, want codex from profile", res.Provider)
	}

	f.mu.Lock()
	child := f.snaps[res.ID]
	deliveries := append([]delivery(nil), f.delivered...)
	f.mu.Unlock()

	if child.ModelChoice != "gpt-5.3-codex" {
		t.Fatalf("child model = %q, want gpt-5.3-codex", child.ModelChoice)
	}
	if child.Permission != agent.PermissionPlan {
		t.Fatalf("child permission = %q, want plan (stricter than caller auto)", child.Permission)
	}
	if len(deliveries) != 1 {
		t.Fatalf("deliveries = %d, want 1", len(deliveries))
	}
	wantPrefix := "[Agent Profile: Code Reviewer]\nStay strictly read-only and cite file:line.\n\nReview internal/auth changes"
	if !strings.Contains(deliveries[0].text, wantPrefix) {
		t.Fatalf("delivered prompt missing profile instructions header:\n%s", deliveries[0].text)
	}

	// Resolve by exact ID as well.
	res2, err := o.CreateAgent("root", CreateRequest{
		Profile: "profile:reviewer",
		Prompt:  "Second review pass",
	})
	if err != nil {
		t.Fatalf("CreateAgent with profile ID: %v", err)
	}
	if res2.Provider != agent.Codex {
		t.Fatalf("res2 provider = %q, want codex", res2.Provider)
	}
}

func TestCreateAgentProfileErrors(t *testing.T) {
	f := newFake()
	oNoProfiles := New(Options{
		Sessions: f,
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		After:    func(time.Duration, func()) {},
	})
	if _, err := oNoProfiles.CreateAgent("root", CreateRequest{Profile: "Code Reviewer", Prompt: "check"}); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("expected unconfigured profiles error, got %v", err)
	}

	oUnknown := New(Options{
		Sessions:        f,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		After:           func(time.Duration, func()) {},
		ProfileResolver: func(string) (ProfileSpec, bool) { return ProfileSpec{}, false },
	})
	if _, err := oUnknown.CreateAgent("root", CreateRequest{Profile: "Nonexistent", Prompt: "check"}); err == nil || !strings.Contains(err.Error(), "Nonexistent") {
		t.Fatalf("expected unknown profile error naming profile, got %v", err)
	}
}

func TestCreateAgentProfileEnforcesStrictPermissionCeiling(t *testing.T) {
	cases := []struct {
		name        string
		callerProv  agent.Provider
		callerPerm  agent.Permission
		profileProv agent.Provider
		profilePerm agent.Permission
		wantPerm    agent.Permission
	}{
		{
			name:        "auto profile cannot escalate ask caller",
			callerProv:  agent.Claude,
			callerPerm:  agent.PermissionAsk,
			profileProv: agent.Claude,
			profilePerm: agent.PermissionAuto,
			wantPerm:    agent.PermissionAsk,
		},
		{
			name:        "edit profile cannot escalate plan caller",
			callerProv:  agent.Claude,
			callerPerm:  agent.PermissionPlan,
			profileProv: agent.Claude,
			profilePerm: agent.PermissionEdit,
			wantPerm:    agent.PermissionPlan,
		},
		{
			name:        "codex sandbox edit (freedom 3) cannot escalate claude edit (freedom 2)",
			callerProv:  agent.Claude,
			callerPerm:  agent.PermissionEdit,
			profileProv: agent.Codex,
			profilePerm: agent.PermissionEdit,
			wantPerm:    agent.PermissionAsk,
		},
		{
			name:        "plan profile restricts auto caller",
			callerProv:  agent.Claude,
			callerPerm:  agent.PermissionAuto,
			profileProv: agent.Claude,
			profilePerm: agent.PermissionPlan,
			wantPerm:    agent.PermissionPlan,
		},
		{
			name:        "edit profile restricts auto caller",
			callerProv:  agent.Claude,
			callerPerm:  agent.PermissionAuto,
			profileProv: agent.Claude,
			profilePerm: agent.PermissionEdit,
			wantPerm:    agent.PermissionEdit,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake()
			f.snaps["root"] = agent.Snapshot{
				ID:         "root",
				Title:      "parent",
				Provider:   tc.callerProv,
				Permission: tc.callerPerm,
				Cwd:        "/repo",
			}
			o := New(Options{
				Sessions: f,
				Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
				After:    func(time.Duration, func()) {},
				ProfileResolver: func(string) (ProfileSpec, bool) {
					return ProfileSpec{
						ID:         "p1",
						Name:       "Test Profile",
						Provider:   tc.profileProv,
						Permission: tc.profilePerm,
					}, true
				},
			})
			res, err := o.CreateAgent("root", CreateRequest{
				Profile: "p1",
				Prompt:  "verify security ceiling",
			})
			if err != nil {
				t.Fatalf("CreateAgent: %v", err)
			}
			f.mu.Lock()
			got := f.snaps[res.ID].Permission
			f.mu.Unlock()
			if got != tc.wantPerm {
				t.Fatalf("child permission = %q, want %q", got, tc.wantPerm)
			}
			if agent.Freedom(res.Provider, got) > agent.Freedom(tc.callerProv, tc.callerPerm) {
				t.Fatalf("permission escalation: child freedom %d > caller freedom %d",
					agent.Freedom(res.Provider, got), agent.Freedom(tc.callerProv, tc.callerPerm))
			}
		})
	}
}
