package config

import (
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

func TestProfilesStoreDefaultsAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	st, err := OpenProfiles(path)
	if err != nil {
		t.Fatalf("OpenProfiles: %v", err)
	}
	if len(st.Profiles()) < 3 || len(st.Squads()) < 1 {
		t.Fatalf("expected built-in profiles & squad, got profiles=%d squads=%d", len(st.Profiles()), len(st.Squads()))
	}

	saved, err := st.SaveProfile(AgentProfile{
		Name:         "Security Auditor",
		Description:  "Audits auth & crypto paths",
		Provider:     agent.Claude,
		Permission:   agent.PermissionPlan,
		Instructions: "Check OWASP top 10",
	})
	if err != nil || saved.ID == "" {
		t.Fatalf("SaveProfile = %+v, err=%v", saved, err)
	}
	sq, err := st.SaveSquad(Squad{
		Name:             "Security Hardening",
		LeadProfileID:    saved.ID,
		MemberProfileIDs: []string{"profile:tester"},
		Worktree:         true,
	})
	if err != nil || sq.ID == "" {
		t.Fatalf("SaveSquad = %+v, err=%v", sq, err)
	}

	st2, err := OpenProfiles(path)
	if err != nil {
		t.Fatalf("re-open: %v", err)
	}
	if _, ok := st2.ProfileByID(saved.ID); !ok {
		t.Fatalf("reloaded store missing custom profile %q", saved.ID)
	}
	if len(st2.Squads()) != 2 {
		t.Fatalf("reloaded squads = %d, want 2", len(st2.Squads()))
	}
}
