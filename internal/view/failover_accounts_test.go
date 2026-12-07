package view

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

func setupQuotaExhaustedRig(t *testing.T, autoFailover bool) (*settingsRig, *config.AccountsStore, time.Time) {
	t.Helper()
	r := newSettingsRig(t)
	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	resetAt := now.Add(30 * time.Minute)
	r.m.now = func() time.Time { return now }

	next := r.store.Get().Clone()
	next.Routing.AutoFailoverAccount = autoFailover
	if err := r.store.Save(next); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	r.core.quotas = []quota.Snapshot{
		{
			Provider:  agent.Claude,
			Available: true,
			Windows:   []quota.Window{{Kind: quota.FiveHour, UsedPercent: 100, ResetsAt: resetAt}},
		},
	}
	sessions := r.core.Sessions()
	sessions[0].Status = agent.StatusFailed
	sessions[0].Items = append(sessions[0].Items, agent.Item{
		ID:   "err-429",
		Kind: agent.ItemNote,
		Text: "HTTP 429: usage limit reached",
	})
	r.core.replace(sessions)

	accts := config.NewMemoryAccountsStore()
	_, _ = accts.Save(config.Account{Name: "Primary Account", Provider: agent.Claude, ExtraEnv: []string{"ANTHROPIC_AUTH_TOKEN=sk-primary"}})
	_, _ = accts.Save(config.Account{Name: "Backup Account", Provider: agent.Claude, ExtraEnv: []string{"ANTHROPIC_AUTH_TOKEN=sk-backup"}})
	r.m.SetAccountsStore(accts)
	r.m.Refresh()
	return r, accts, resetAt
}

func TestFailover429AutoSwitchAndOneShotResume(t *testing.T) {
	r, accts, _ := setupQuotaExhaustedRig(t, true)
	tt := newTester(t, r.m)

	// First frame triggers auto-failover; second frame renders queued toast and
	// must NOT trigger a second switch or double-send.
	tt.Frame()
	tt.Frame()

	act, ok := accts.ActiveFor(agent.Claude)
	if !ok || act.Name != "Backup Account" {
		t.Fatalf("active account = %+v, want Backup Account", act)
	}

	sent := r.core.sentMessages()
	if len(sent) != 1 {
		t.Fatalf("sentMessages len = %d, want exactly 1 (no double-send): %+v", len(sent), sent)
	}
	if sent[0].sessionID != "s-claude" || sent[0].text != locales.QuotaExhaustedResumePrompt() {
		t.Fatalf("sent[0] = %+v, want session s-claude with resume prompt", sent[0])
	}

	wantToast := "Auto-switched Claude to Backup Account and resumed"
	if !tt.HasText(wantToast) {
		t.Fatalf("expected failover toast %q in %q", wantToast, strings.Join(tt.Texts(), " | "))
	}
}

func TestFailover429DisabledShowsManualBanner(t *testing.T) {
	r, accts, resetAt := setupQuotaExhaustedRig(t, false)
	tt := newTester(t, r.m)
	tt.Frame()

	act, ok := accts.ActiveFor(agent.Claude)
	if !ok || act.Name != "Primary Account" {
		t.Fatalf("active account = %+v, want Primary Account unchanged", act)
	}
	if sent := r.core.sentMessages(); len(sent) != 0 {
		t.Fatalf("expected no auto-sent messages when disabled, got %+v", sent)
	}
	wantTitle := locales.QuotaExhaustedTitle("Claude")
	wantAuto := locales.QuotaExhaustedAutoResume(resetAt.Add(15 * time.Second).Local().Format("15:04"))
	if !tt.HasText(wantTitle) || !tt.HasText(wantAuto) {
		t.Fatalf("expected manual quota banner (%q, %q) in %q", wantTitle, wantAuto, strings.Join(tt.Texts(), " | "))
	}
}

func TestAccountsSettingsCodingPlanPresetsAndCCSwitchImport(t *testing.T) {
	r := newSettingsRig(t)
	home := t.TempDir()
	r.m.home = home
	accts := config.NewMemoryAccountsStore()
	r.m.SetAccountsStore(accts)

	tt := openSettingsPage(t, r)
	// Focus AI Agents & Accounts tab so the entire Accounts section is visible.
	if err := tt.Click(locales.SettingsNavAgents()); err != nil {
		t.Fatalf("click AI Agents nav tab: %v", err)
	}
	tt.Frame()

	// 1. Toggle Auto-Failover switch and verify persistence.
	flip(t, tt, "Auto-Failover on 429 / Quota Limit")
	if !r.store.Get().Routing.AutoFailoverAccount {
		t.Fatal("expected AutoFailoverAccount=true after toggling switch")
	}

	// 2. Click a Coding Plan preset pill and verify the Add Account form is prefilled.
	if err := tt.Click("Volcengine Ark"); err != nil {
		t.Fatalf("click Volcengine Ark preset: %v", err)
	}
	tt.Frame()
	if r.m.settings.acctEditName != "Volcengine Ark" {
		t.Fatalf("acctEditName = %q, want Volcengine Ark", r.m.settings.acctEditName)
	}
	if r.m.settings.acctEditProv != agent.Claude {
		t.Fatalf("acctEditProv = %q, want claude", r.m.settings.acctEditProv)
	}
	if !strings.Contains(r.m.settings.acctEditEnv, "ANTHROPIC_BASE_URL=https://ark.cn-beijing.volces.com/api/coding") {
		t.Fatalf("acctEditEnv = %q, missing Ark base URL", r.m.settings.acctEditEnv)
	}

	// 3. Open Import from CC Switch panel, paste JSON, and click Import JSON.
	if err := tt.Click("Import from CC Switch"); err != nil {
		t.Fatalf("click Import from CC Switch: %v", err)
	}
	tt.Frame()

	imp := r.m.accountsImportState()
	imp.json = `{"providers":[{"name":"GLM Backup","provider":"claude","settingsConfig":{"env":{"ANTHROPIC_BASE_URL":"https://open.bigmodel.cn/api/anthropic","ANTHROPIC_AUTH_TOKEN":"sk-glm-test"}}}]}`
	tt.Frame()

	if err := tt.Click("Import JSON"); err != nil {
		t.Fatalf("click Import JSON: %v", err)
	}
	tt.Frame()

	list := accts.List()
	if len(list) != 1 || list[0].Name != "GLM Backup" || list[0].Provider != agent.Claude {
		t.Fatalf("accounts after JSON import = %+v, want [GLM Backup]", list)
	}

	// 4. Write ~/.cc-switch/config.json in temp home and test Detect ~/.cc-switch.
	ccDir := filepath.Join(home, ".cc-switch")
	if err := os.MkdirAll(ccDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ccFile := filepath.Join(ccDir, "config.json")
	ccContent := `{"env":{"ANTHROPIC_BASE_URL":"https://api.moonshot.cn/anthropic","ANTHROPIC_AUTH_TOKEN":"sk-kimi-detected"}}`
	if err := os.WriteFile(ccFile, []byte(ccContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Re-open the collapsible panel (it auto-closed on successful JSON import).
	if err := tt.Click("Import from CC Switch"); err != nil {
		t.Fatalf("re-open Import from CC Switch: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Detect ~/.cc-switch"); err != nil {
		t.Fatalf("click Detect ~/.cc-switch: %v", err)
	}
	tt.Frame()

	list = accts.List()
	if len(list) != 2 {
		t.Fatalf("accounts after detect = %+v, want 2 accounts", list)
	}
	if !tt.HasText("Imported 1 account") {
		t.Fatalf("expected detect import toast in %q", strings.Join(tt.Texts(), " | "))
	}

	// Ensure no stale UI handles/panics on extra frame.
	tt.Frame()
	_ = ui.RoleButton
}
