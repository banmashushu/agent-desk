package agent

import "testing"

func TestPermissionsFitTheAgent(t *testing.T) {
	if got := Permissions(Claude); len(got) != 4 || got[0] != PermissionPlan || got[3] != PermissionAuto {
		t.Fatalf("claude = %v", got)
	}
	if got := Permissions(Codex); len(got) != 3 || got[0] != PermissionAsk || got[2] != PermissionAuto {
		t.Fatalf("codex = %v", got)
	}
	cases := []struct {
		p    Provider
		want Permission
		got  Permission
	}{
		{Claude, "", PermissionAsk},
		{Codex, "", PermissionEdit},
		{Codex, PermissionPlan, PermissionAsk},
		{Claude, PermissionPlan, PermissionPlan},
		{Codex, PermissionAsk, PermissionAsk},
		{Claude, "bypassPermissions", PermissionPlan},
	}
	for _, c := range cases {
		if got := FitPermission(c.p, c.want); got != c.got {
			t.Errorf("FitPermission(%s, %q) = %q, want %q", c.p, c.want, got, c.got)
		}
	}
}

func TestFreedomComparesAcrossAgents(t *testing.T) {
	if Freedom(Codex, PermissionEdit) <= Freedom(Claude, PermissionEdit) {
		t.Fatal("Codex's auto-edit runs commands unasked: it is freer than Claude's")
	}
	if Freedom(Codex, PermissionAsk) != Freedom(Claude, PermissionAsk) || Freedom(Claude, PermissionPlan) != 0 {
		t.Fatal("asking is asking")
	}
	if Freedom(Claude, PermissionAuto) <= Freedom(Codex, PermissionEdit) || Freedom(Codex, PermissionAuto) != Freedom(Claude, PermissionAuto) {
		t.Fatal("a reviewer answering for the user is the freest")
	}
	cases := []struct {
		p     Provider
		limit int
		want  Permission
	}{
		{Codex, 2, PermissionAsk}, // under Claude's auto-edit
		{Codex, 3, PermissionEdit},
		{Codex, 0, PermissionAsk}, // nothing as careful as plan: its most careful
		{Claude, 3, PermissionEdit},
		{Claude, 1, PermissionAsk},
		{Claude, 0, PermissionPlan},
		{Codex, 4, PermissionAuto},
	}
	for _, c := range cases {
		if got := Within(c.p, c.limit); got != c.want {
			t.Errorf("Within(%s, %d) = %q, want %q", c.p, c.limit, got, c.want)
		}
	}
}

func TestStricter(t *testing.T) {
	if PermissionEdit.Stricter(PermissionAsk) != PermissionAsk || PermissionPlan.Stricter(PermissionEdit) != PermissionPlan {
		t.Fatal("Stricter picked the looser one")
	}
	if !PermissionAsk.Valid() || Permission("bypassPermissions").Valid() || Permission("").Valid() {
		t.Fatal("Valid misjudges")
	}
}
