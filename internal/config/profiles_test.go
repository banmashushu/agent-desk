package config

import (
	"os"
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

func TestProfilesStoreRefusesOverwriteWhenCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	corruptRaw := []byte(`{"profiles": [BROKEN JSON`)
	if err := os.WriteFile(path, corruptRaw, 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	st, err := OpenProfiles(path)
	if err == nil {
		t.Fatal("expected error opening corrupt profiles.json")
	}
	if _, err := st.SaveProfile(AgentProfile{Name: "Test", Provider: agent.Claude}); err == nil {
		t.Fatal("expected SaveProfile to refuse overwriting corrupt file")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if string(got) != string(corruptRaw) {
		t.Fatalf("corrupt file was overwritten: got %q", string(got))
	}
}
