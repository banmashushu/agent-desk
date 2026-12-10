package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
)

func TestRRuleToCron(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"FREQ=DAILY;BYHOUR=9;BYMINUTE=0;BYSECOND=0", "0 9 * * *", true},
		{"FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=9;BYMINUTE=30", "30 9 * * 1-5", true},
		{"FREQ=HOURLY;INTERVAL=2;BYMINUTE=15", "15 */2 * * *", true},
		{"FREQ=MONTHLY;BYMONTHDAY=1;BYHOUR=8;BYMINUTE=0", "0 8 1 * *", true},
		{"0 10 * * *", "0 10 * * *", true},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := RRuleToCron(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("RRuleToCron(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDiscoverExternalAutomationsCodexAndClaude(t *testing.T) {
	root := t.TempDir()
	codexDir := filepath.Join(root, ".codex")
	claudeDir := filepath.Join(root, ".claude")
	claudeSupport := filepath.Join(root, "ClaudeSupport")

	// --- 1. Seed Codex automation.toml + rollout JSONL ---
	codexAutoDir := filepath.Join(codexDir, "automations", "daily-board")
	if err := os.MkdirAll(codexAutoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tomlBody := `version = 1
id = "daily-board"
kind = "heartbeat"
name = "Daily Midplatform Board"
prompt = "Refresh board from Jira and report changes."
status = "ACTIVE"
rrule = "FREQ=DAILY;BYHOUR=9;BYMINUTE=0;BYSECOND=0"
cwds = ["/repo/midplatform"]
target_thread_id = "thr-codex-1"
`
	if err := os.WriteFile(filepath.Join(codexAutoDir, "automation.toml"), []byte(tomlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	rolloutDir := filepath.Join(codexDir, "sessions", "2026", "12", "10")
	if err := os.MkdirAll(rolloutDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rolloutLines := strings.Join([]string{
		`{"timestamp":"2026-12-09T01:00:00Z","type":"session_meta","payload":{"cwd":"/repo/midplatform"}}`,
		`{"timestamp":"2026-12-09T01:00:01Z","type":"event_msg","payload":{"type":"turn_started"}}`,
		`{"timestamp":"2026-12-09T01:02:00Z","type":"event_msg","payload":{"type":"task_complete","root_turn_id":"turn-1","last_agent_message":"<heartbeat>\n<automation_id>daily-board</automation_id>\n<decision>SILENT</decision>\n<message>No changes today.</message>\n</heartbeat>"}}`,
		`{"timestamp":"2026-12-10T01:00:01Z","type":"event_msg","payload":{"type":"turn_started"}}`,
		`{"timestamp":"2026-12-10T01:03:00Z","type":"event_msg","payload":{"type":"task_complete","root_turn_id":"turn-2","last_agent_message":"<heartbeat>\n<automation_id>daily-board</automation_id>\n<decision>NOTIFY</decision>\n<message>3 Jira issues completed overnight.\nDetails attached.</message>\n</heartbeat>"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(rolloutDir, "rollout-2026-12-10T01-00-00-thr-codex-1.jsonl"), []byte(rolloutLines), 0o600); err != nil {
		t.Fatal(err)
	}

	// --- 2. Seed Claude scheduled-tasks.json + SKILL.md + project run JSONL ---
	skillPath := filepath.Join(claudeDir, "scheduled-tasks", "jira-pr", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	skillBody := "---\nname: jira-pr\ndescription: Sync GitHub PR labels from Jira release dates\n---\n\nCheck open PRs and update labels.\n"
	if err := os.WriteFile(skillPath, []byte(skillBody), 0o600); err != nil {
		t.Fatal(err)
	}
	desktopJSONDir := filepath.Join(claudeSupport, "claude-code-sessions", "org-1", "proj-1")
	if err := os.MkdirAll(desktopJSONDir, 0o755); err != nil {
		t.Fatal(err)
	}
	desktopJSON := `{
  "scheduledTasks": [
    {
      "id": "jira-pr",
      "displayName": "Sync PR Labels",
      "cronExpression": "0 10 * * *",
      "enabled": true,
      "filePath": "` + filepath.ToSlash(skillPath) + `",
      "lastRunAt": "2026-12-10T02:09:00Z",
      "cwd": "/repo/harbor",
      "permissionMode": "auto"
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(desktopJSONDir, "scheduled-tasks.json"), []byte(desktopJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeProjDir := filepath.Join(claudeDir, "projects", "-repo-harbor")
	if err := os.MkdirAll(claudeProjDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeRunLines := strings.Join([]string{
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-10T02:09:04Z","sessionId":"claude-run-1","content":"<scheduled-task name=\"jira-pr\" file=\"` + filepath.ToSlash(skillPath) + `\">run</scheduled-task>"}`,
		`{"type":"user","timestamp":"2026-12-10T02:09:05Z","sessionId":"claude-run-1","cwd":"/repo/harbor","message":{"role":"user","content":"run"}}`,
		`{"type":"assistant","timestamp":"2026-12-10T02:09:40Z","sessionId":"claude-run-1","cwd":"/repo/harbor","message":{"role":"assistant","content":[{"type":"text","text":"PR labels updated for 2 pull requests."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(claudeProjDir, "claude-run-1.jsonl"), []byte(claudeRunLines), 0o600); err != nil {
		t.Fatal(err)
	}

	// --- 3. Also seed an orphan Claude SKILL.md with state-file fallback ---
	orphanSkill := filepath.Join(claudeDir, "scheduled-tasks", "orphan-check", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(orphanSkill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphanSkill, []byte("---\nname: Orphan Check\n---\n\nRun orphan check.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(claudeDir, "scheduled-task-state")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "orphan-check.json"), []byte(`{"run_time":"2026-12-08T10:00+08:00 (Tue)","ok":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	items, err := DiscoverExternalAutomationsWithOptions(ExternalAutomationOptions{
		HomeDir:             root,
		CodexDir:            codexDir,
		ClaudeDir:           claudeDir,
		ClaudeAppSupportDir: claudeSupport,
	})
	if err != nil {
		t.Fatalf("DiscoverExternalAutomationsWithOptions: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("discovered %d external automations, want 3: %+v", len(items), items)
	}

	byKey := map[string]ExternalAutomation{}
	for _, it := range items {
		byKey[it.Key()] = it
	}

	codex := byKey["codex:daily-board"]
	if codex.Name != "Daily Midplatform Board" || codex.Schedule != "0 9 * * *" || codex.Provider != agent.Codex || !codex.ReuseSession || codex.ThreadID != "thr-codex-1" {
		t.Fatalf("unexpected codex automation: %+v", codex)
	}
	if len(codex.Runs) != 2 {
		t.Fatalf("codex runs len = %d, want 2", len(codex.Runs))
	}
	if codex.Runs[0].ID != "turn-2" || codex.Runs[0].Decision != "NOTIFY" || !strings.Contains(codex.Runs[0].Summary, "3 Jira issues completed") {
		t.Fatalf("newest codex run = %+v", codex.Runs[0])
	}
	if codex.Runs[1].ID != "turn-1" || codex.Runs[1].Decision != "SILENT" {
		t.Fatalf("older codex run = %+v", codex.Runs[1])
	}

	claude := byKey["claude:jira-pr"]
	if claude.Name != "Sync PR Labels" || claude.Schedule != "0 10 * * *" || claude.Cwd != "/repo/harbor" || claude.Prompt != "Check open PRs and update labels." {
		t.Fatalf("unexpected claude automation: %+v", claude)
	}
	if len(claude.Runs) != 1 || claude.Runs[0].SessionID != "claude-run-1" || claude.Runs[0].Summary != "PR labels updated for 2 pull requests." {
		t.Fatalf("claude runs = %+v", claude.Runs)
	}

	orphan := byKey["claude:orphan-check"]
	if len(orphan.Runs) != 1 || !strings.Contains(orphan.Runs[0].Summary, "2026-12-08T10:00+08:00") {
		t.Fatalf("orphan runs = %+v", orphan.Runs)
	}

	// Verify ToAutomation + Import + Re-sync preserves Agent Desk run history.
	st, err := OpenAutomations(filepath.Join(root, "automations.json"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := st.Import([]Automation{codex.ToAutomation("/fallback", false)}, false)
	if err != nil || res.Added != 1 {
		t.Fatalf("Import codex = (%+v, %v)", res, err)
	}
	savedID := res.Automations[0].ID
	if _, err := st.RecordRunStarted(savedID, AutomationRun{
		StartedAt: time.Now().UTC(),
		Trigger:   TriggerCron,
		SessionID: "desk-sess-1",
	}); err != nil {
		t.Fatal(err)
	}
	// Re-sync updated prompt via Import(overwrite=true) matches ExternalSource+ExternalID.
	codex.Name = "Daily Midplatform Board Renamed"
	codex.Prompt = "Updated prompt v2"
	res2, err := st.Import([]Automation{codex.ToAutomation("/fallback", false)}, true)
	if err != nil || res2.Updated != 1 {
		t.Fatalf("Re-sync codex = (%+v, %v)", res2, err)
	}
	got := st.List()[0]
	if got.ID != savedID || got.Prompt != "Updated prompt v2" || len(got.History) != 1 {
		t.Fatalf("after re-sync: %+v", got)
	}
}

func TestRRuleToCronRejectsUnsupportedModifiers(t *testing.T) {
	unsupported := []string{
		"FREQ=WEEKLY;INTERVAL=2;BYDAY=MO;BYHOUR=9;BYMINUTE=0",
		"FREQ=MONTHLY;INTERVAL=2;BYMONTHDAY=1;BYHOUR=9;BYMINUTE=0",
		"FREQ=MONTHLY;BYMONTH=1,6;BYMONTHDAY=15;BYHOUR=9;BYMINUTE=0",
		"FREQ=DAILY;BYDAY=MO,FR;BYHOUR=9;BYMINUTE=0",
		"FREQ=WEEKLY;BYDAY=1MO;BYHOUR=9;BYMINUTE=0",
		"FREQ=WEEKLY;BYDAY=-1FR;BYHOUR=9;BYMINUTE=0",
		"FREQ=WEEKLY;BYDAY=MO,BOGUS;BYHOUR=9;BYMINUTE=0",
	}
	for _, rrule := range unsupported {
		if got, ok := RRuleToCron(rrule); ok {
			t.Errorf("RRuleToCron(%q) = (%q, true), want (\"\", false)", rrule, got)
		}
	}
}

func TestParseSimpleTOMLHardening(t *testing.T) {
	src := `version = 1 # top-level comment
id = "auto-1" # inline comment
name = 'Check #123' # literal with hash inside
status = "ACTIVE" # active
prompt = """
\nKeep leading escaped newline and # hash"""
cwds = [
  '/repo/[v2]/app', # single-quoted path with bracket
  "/other/[test]/dir",
]

[metadata]
name = "should-not-overwrite-top-level"
status = "PAUSED"
`
	parsed := parseSimpleTOML(src)
	if parsed.str("id") != "auto-1" {
		t.Fatalf("id = %q, want auto-1", parsed.str("id"))
	}
	if parsed.str("name") != "Check #123" {
		t.Fatalf("name = %q, want 'Check #123'", parsed.str("name"))
	}
	if parsed.str("status") != "ACTIVE" {
		t.Fatalf("status = %q, want ACTIVE", parsed.str("status"))
	}
	if parsed.str("prompt") != "\nKeep leading escaped newline and # hash" {
		t.Fatalf("prompt = %q, want leading escaped newline preserved", parsed.str("prompt"))
	}
	cwds := parsed.list("cwds")
	if len(cwds) != 2 || cwds[0] != "/repo/[v2]/app" || cwds[1] != "/other/[test]/dir" {
		t.Fatalf("cwds = %#v, want [/repo/[v2]/app /other/[test]/dir]", cwds)
	}
}

func TestBoundedJSONLLineSkipsOversizedLines(t *testing.T) {
	root := t.TempDir()
	hugePad := strings.Repeat("x", externalScanLineMaxBytes+64*1024)

	// 1. Codex rollout with an oversized line before a valid task_complete line.
	codexPath := filepath.Join(root, "rollout-thr-big.jsonl")
	codexData := strings.Join([]string{
		`{"timestamp":"2026-12-10T01:00:00Z","type":"session_meta","payload":{"cwd":"/repo"}}`,
		`{"timestamp":"2026-12-10T01:00:01Z","type":"event_msg","payload":{"type":"turn_started"}}`,
		`{"type":"huge","blob":"` + hugePad + `"}`,
		`{"timestamp":"2026-12-10T01:02:00Z","type":"event_msg","payload":{"type":"task_complete","root_turn_id":"turn-after-huge","last_agent_message":"Completed after huge line"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(codexPath, []byte(codexData), 0o600); err != nil {
		t.Fatal(err)
	}
	codexRuns := loadCodexAutomationRunsFromPath(codexPath, "thr-big", "", 10)
	if len(codexRuns) != 1 || codexRuns[0].ID != "turn-after-huge" || codexRuns[0].Summary != "Completed after huge line" {
		t.Fatalf("codexRuns = %+v, want 1 run after oversized line", codexRuns)
	}

	// 2. Claude run JSONL with an oversized line before the final assistant reply.
	claudePath := filepath.Join(root, "claude-big.jsonl")
	claudeData := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-10T02:00:00Z","sessionId":"claude-big","cwd":"/repo","message":{"role":"user","content":"go"}}`,
		`{"type":"tool_result","blob":"` + hugePad + `"}`,
		`{"type":"assistant","timestamp":"2026-12-10T02:01:00Z","sessionId":"claude-big","cwd":"/repo","message":{"role":"assistant","content":[{"type":"text","text":"Reply after huge line"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(claudePath, []byte(claudeData), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeRun, ok := parseClaudeScheduledRunJSONL(claudePath)
	if !ok || claudeRun.Summary != "Reply after huge line" {
		t.Fatalf("claudeRun = (%+v, %v), want reply after oversized line", claudeRun, ok)
	}
}

func TestDiscoverClaudeRejectsUnsafeIDAndParsesSpaceSeparatedStateDate(t *testing.T) {
	root := t.TempDir()
	claudeDir := filepath.Join(root, ".claude")
	claudeSupport := filepath.Join(root, "ClaudeSupport")
	desktopJSONDir := filepath.Join(claudeSupport, "claude-code-sessions", "org-1", "proj-1")
	if err := os.MkdirAll(desktopJSONDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed a malicious traversal entry alongside a valid task.
	desktopJSON := `{
  "scheduledTasks": [
    {"id": "../../escape", "displayName": "Bad1", "cronExpression": "0 9 * * *", "enabled": true},
    {"id": "bad/slash", "displayName": "Bad2", "cronExpression": "0 9 * * *", "enabled": true},
    {"id": "bad\\backslash", "displayName": "Bad3", "cronExpression": "0 9 * * *", "enabled": true},
    {"id": "safe-task", "displayName": "Safe Task", "cronExpression": "0 9 * * *", "enabled": true, "cwd": "/repo/app"}
  ]
}`
	if err := os.WriteFile(filepath.Join(desktopJSONDir, "scheduled-tasks.json"), []byte(desktopJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(claudeDir, "scheduled-task-state")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "safe-task.json"), []byte(`{"run_time":"2026-12-10 15:04 (Thu)","ok":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	items, err := DiscoverExternalAutomationsWithOptions(ExternalAutomationOptions{
		HomeDir:             root,
		CodexDir:            filepath.Join(root, ".codex"),
		ClaudeDir:           claudeDir,
		ClaudeAppSupportDir: claudeSupport,
	})
	if err != nil {
		t.Fatalf("DiscoverExternalAutomationsWithOptions: %v", err)
	}
	if len(items) != 1 || items[0].ID != "safe-task" {
		t.Fatalf("expected only safe-task, got %+v", items)
	}
	if len(items[0].Runs) != 1 {
		t.Fatalf("expected 1 fallback state run, got %+v", items[0].Runs)
	}
	wantAt := time.Date(2026, 12, 10, 15, 4, 0, 0, time.UTC)
	if !items[0].Runs[0].StartedAt.Equal(wantAt) {
		t.Fatalf("fallback StartedAt = %v, want %v", items[0].Runs[0].StartedAt, wantAt)
	}
}
