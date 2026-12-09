package view

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/locales"
)

func TestMemoryHubDistillSaveAndSyncThreeRuleFiles(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}

	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Memories = st
	sessions := r.core.Sessions()
	sessions[0].Cwd = proj
	r.core.replace(sessions)
	m.Refresh()

	tt := newTester(t, m)
	m.OpenMemoryHub()
	tt.Frame()

	// Distill from current session populates the form.
	if err := tt.Click(locales.MemoryDistill()); err != nil {
		t.Fatalf("click distill: %v", err)
	}
	tt.Frame()
	if !m.memDlg.adding || m.memDlg.title == "" {
		t.Fatalf("expected distill to open prefilled form, got %+v", m.memDlg)
	}

	m.memDlg.title = "Use go tool mygo vet"
	m.memDlg.content = "Always run go tool mygo vet . before committing."
	tt.Frame()
	if err := tt.Click(locales.MemorySave()); err != nil {
		t.Fatalf("click save memory: %v", err)
	}
	tt.Frame()

	// Sync to AGENTS.md, CLAUDE.md, and .gemini/GEMINI.md.
	if err := tt.Click(locales.MemorySyncRules()); err != nil {
		t.Fatalf("click sync rules: %v", err)
	}
	tt.Frame()

	for _, rel := range config.MemorySyncTargets {
		raw, err := os.ReadFile(filepath.Join(proj, rel))
		if err != nil {
			t.Fatalf("missing synced file %s: %v", rel, err)
		}
		if !strings.Contains(string(raw), "Use go tool mygo vet") {
			t.Fatalf("%s missing memory content:\n%s", rel, string(raw))
		}
	}
}

func TestMemoryModalDraftInboxApproveIgnoreAndKBExport(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsStore, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	mem, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	d1, added, err := mem.AddDraft(config.MemoryEntry{
		Project:  proj,
		Category: config.MemoryCategoryPitfall,
		Title:    "Never run pkill agent-desk",
		Content:  "Run go tool mygo build -skip-dmg instead.",
		Paths:    []string{"internal/desktop/**"},
		Source:   "auto:user-correction",
	})
	if err != nil || !added {
		t.Fatalf("AddDraft d1 = (%v, %v)", added, err)
	}
	d2, added, err := mem.AddDraft(config.MemoryEntry{
		Project:  proj,
		Category: config.MemoryCategoryBuildTest,
		Title:    "Ignore transient failure",
		Content:  "Noise draft.",
		Source:   "auto:fail-fix",
	})
	if err != nil || !added {
		t.Fatalf("AddDraft d2 = (%v, %v)", added, err)
	}

	core := newFakeCore()
	core.sessions = []agent.Snapshot{{
		ID:       "s1",
		Title:    "Dev session",
		Provider: agent.Codex,
		Cwd:      proj,
		Repo:     proj,
	}}
	m := NewModel(core)
	m.UseSettings(Settings{
		Store:    settingsStore,
		Memories: mem,
		Locale:   func() string { return "en" },
	})
	m.Select("s1")

	// Sidebar shows draft badge count "2" before opening modal.
	tt := ui.NewTester(m.Root, 1280, 900)
	if !tt.HasText("2") {
		t.Fatalf("expected sidebar draft count badge 2; texts = %q", tt.Texts())
	}

	if err := tt.Click(locales.MemoryTitle()); err != nil {
		t.Fatalf("click sidebar knowledge base: %v", err)
	}
	// Since there are 2 drafts and 0 active entries, OpenMemoryHub lands on Drafts tab.
	if m.memDlg.tab != memoryTabDrafts {
		t.Fatalf("initial tab = %q, want %q", m.memDlg.tab, memoryTabDrafts)
	}

	// Approve d1 and ignore d2 directly through the modal buttons.
	if err := tt.Click("approve " + d1.ID); err != nil {
		t.Fatalf("click approve: %v", err)
	}
	if err := tt.Click("ignore " + d2.ID); err != nil {
		t.Fatalf("click ignore: %v", err)
	}

	if got := mem.DraftCountForProject(proj); got != 0 {
		t.Fatalf("remaining drafts = %d, want 0", got)
	}
	if got := len(mem.ListForProject(proj)); got != 1 {
		t.Fatalf("active entries = %d, want 1", got)
	}

	// Switch to Knowledge Base tab and click Export .md KB.
	if err := tt.Click(locales.MemoryTabActive()); err != nil {
		t.Fatalf("click active tab: %v", err)
	}
	if err := tt.Click(locales.MemoryExportKB()); err != nil {
		t.Fatalf("click export kb: %v", err)
	}

	if _, err := os.Stat(filepath.Join(proj, ".agent-desk", "kb", "INDEX.md")); err != nil {
		t.Fatalf("expected exported .agent-desk/kb/INDEX.md: %v", err)
	}
}

// A failed "ignore forever" write must surface an error toast and leave the
// draft in the inbox so the user can retry.
func TestMemoryModalIgnoreDraftFailureShowsErrorAndKeepsDraft(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsStore, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	mem, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	d, added, err := mem.AddDraft(config.MemoryEntry{
		Project:  proj,
		Category: config.MemoryCategoryBuildTest,
		Title:    "Ignore transient failure",
		Content:  "Noise draft.",
	})
	if err != nil || !added {
		t.Fatalf("AddDraft = (%v, %v)", added, err)
	}
	// Block the ignore list: a non-empty directory where the file should go.
	if err := os.MkdirAll(filepath.Join(dir, "memory-ignored.json", "blocker"), 0o755); err != nil {
		t.Fatal(err)
	}

	core := newFakeCore()
	core.sessions = []agent.Snapshot{{ID: "s1", Title: "Dev session", Provider: agent.Codex, Cwd: proj, Repo: proj}}
	m := NewModel(core)
	m.UseSettings(Settings{Store: settingsStore, Memories: mem, Locale: func() string { return "en" }})
	m.Select("s1")
	tt := ui.NewTester(m.Root, 1280, 900)
	if err := tt.Click(locales.MemoryTitle()); err != nil {
		t.Fatalf("click sidebar knowledge base: %v", err)
	}
	if err := tt.Click("ignore " + d.ID); err != nil {
		t.Fatalf("click ignore: %v", err)
	}
	tt.Frame()
	if !tt.HasText(locales.MemorySaveFailed()) {
		t.Fatalf("no error toast after failed ignore; texts = %q", tt.Texts())
	}
	if tt.HasText(locales.MemoryDraftIgnored()) {
		t.Fatalf("success toast shown for a failed ignore; texts = %q", tt.Texts())
	}
	if got := mem.DraftCountForProject(proj); got != 1 {
		t.Fatalf("draft count after failed ignore = %d, want 1", got)
	}
}

func newMemoryTestModel(t *testing.T, dir, proj string, mem *config.MemoryStore) *Model {
	t.Helper()
	settingsStore, err := config.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.sessions = []agent.Snapshot{{ID: "s1", Title: "Dev session", Provider: agent.Codex, Cwd: proj, Repo: proj}}
	m := NewModel(core)
	m.UseSettings(Settings{Store: settingsStore, Memories: mem, Locale: func() string { return "en" }})
	m.Select("s1")
	m.memDlg.project = proj
	return m
}

func kbEntryByTitle(t *testing.T, mem *config.MemoryStore, proj, title string) config.MemoryEntry {
	t.Helper()
	for _, e := range mem.ListForProject(proj) {
		if e.Title == title {
			return e
		}
	}
	t.Fatalf("no entry titled %q", title)
	return config.MemoryEntry{}
}

// Editing a Markdown-backed note in the form: a teammate's save made while
// the form is open must not be overwritten by the next export (both copies
// stay), while an edit without a concurrent change is exported and keeps the
// file's custom frontmatter.
func TestMemoryModalEditMarkdownCarriesOpenedVersion(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	kbDir := filepath.Join(proj, ".agent-desk", "kb", "pitfall")
	if err := os.MkdirAll(kbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sharedPath := filepath.Join(kbDir, "shared.md")
	soloPath := filepath.Join(kbDir, "solo.md")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(sharedPath, "---\ntitle: \"Shared note\"\ncategory: pitfall\nowner: infra\n---\n\nBody A.\n")
	write(soloPath, "---\ntitle: \"Solo note\"\ncategory: pitfall\nowner: infra\n---\n\nSolo A.\n")
	mem, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := newMemoryTestModel(t, dir, proj, mem)

	// 1. Concurrent change while the form is open.
	m.openEditMemoryForm(kbEntryByTitle(t, mem, proj, "Shared note"), false)
	teammate := "---\ntitle: \"Shared note\"\ncategory: pitfall\nowner: infra\n---\n\nBody B.\n"
	write(sharedPath, teammate)
	m.memDlg.content = "Body C."
	m.saveMemoryEntry()
	if m.memDlg.problem != "" {
		t.Fatalf("save problem: %s", m.memDlg.problem)
	}
	if _, err := mem.ExportProjectKB(proj); err != nil {
		t.Fatalf("export: %v", err)
	}
	raw, _ := os.ReadFile(sharedPath)
	if string(raw) != teammate {
		t.Fatalf("teammate's version was overwritten:\n%s", raw)
	}
	var shared []string
	for _, e := range mem.ListForProject(proj) {
		if e.Title == "Shared note" {
			if !e.Conflict {
				t.Fatalf("copy not flagged as conflict: %+v", e)
			}
			shared = append(shared, e.Content)
		}
	}
	if len(shared) != 2 || !(strings.Contains(strings.Join(shared, "|"), "Body B.") && strings.Contains(strings.Join(shared, "|"), "Body C.")) {
		t.Fatalf("want both Body B. and Body C., got %q", shared)
	}

	// 2. Normal edit without a concurrent change.
	m.openEditMemoryForm(kbEntryByTitle(t, mem, proj, "Solo note"), false)
	m.memDlg.content = "Solo C."
	m.saveMemoryEntry()
	if m.memDlg.problem != "" {
		t.Fatalf("save problem: %s", m.memDlg.problem)
	}
	if _, err := mem.ExportProjectKB(proj); err != nil {
		t.Fatalf("export: %v", err)
	}
	raw, _ = os.ReadFile(soloPath)
	if !strings.Contains(string(raw), "Solo C.") || strings.Contains(string(raw), "Solo A.") || !strings.Contains(string(raw), "owner: infra") {
		t.Fatalf("normal edit not exported with custom frontmatter kept:\n%s", raw)
	}
	if e := kbEntryByTitle(t, mem, proj, "Solo note"); e.Conflict || e.Content != "Solo C." {
		t.Fatalf("solo note after export = %+v", e)
	}
}

// "Edit & approve" on a draft keeps the detection fingerprint: replaying the
// same capture is deduplicated, a different failure with the same title is not.
func TestMemoryModalEditApproveKeepsDraftIdentity(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	mem, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}
	captured := config.MemoryEntry{
		Project: proj, Category: config.MemoryCategoryBuildTest,
		Title: "`go test ./internal/view/...` failed", Content: "Error: nil map write",
		Fingerprint: "fp-detected-a", Source: "auto:fail-fix",
	}
	d, added, err := mem.AddDraft(captured)
	if err != nil || !added {
		t.Fatalf("AddDraft = (%v, %v)", added, err)
	}
	m := newMemoryTestModel(t, dir, proj, mem)
	m.openEditMemoryForm(d, true)
	m.memDlg.content = "Initialize the map before writing (edited by user)."
	m.saveMemoryEntry()
	if m.memDlg.problem != "" {
		t.Fatalf("save problem: %s", m.memDlg.problem)
	}
	if mem.DraftCountForProject(proj) != 0 || len(mem.ListForProject(proj)) != 1 {
		t.Fatalf("draft not approved: drafts=%d active=%d", mem.DraftCountForProject(proj), len(mem.ListForProject(proj)))
	}
	if _, added, err := mem.AddDraft(captured); err != nil || added {
		t.Fatalf("replayed capture = (%v, %v), want deduplicated", added, err)
	}
	other := captured
	other.Content, other.Fingerprint = "Error: index out of range", "fp-detected-b"
	if _, added, err := mem.AddDraft(other); err != nil || !added {
		t.Fatalf("different failure with the same title = (%v, %v), want a new draft", added, err)
	}
}

func TestMemoryDistillSpecificSessionDropdownAndReplyActionBar(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	mem, err := config.OpenMemories(filepath.Join(dir, "memories.json"))
	if err != nil {
		t.Fatal(err)
	}

	r := newSettingsRig(t)
	m := r.m
	m.settings.hooks.Memories = mem

	// Two sessions in the same project: active s1 and historical s2.
	s1 := agent.Snapshot{
		ID:       "s-active",
		Provider: agent.Claude,
		Cwd:      proj,
		Title:    "Current Chat",
		Status:   agent.StatusDone,
		Items: []agent.Item{
			{ID: "u1", Kind: agent.ItemUser, Text: "Unrelated question"},
			{ID: "a1", Kind: agent.ItemAgent, Text: "Unrelated answer"},
			{ID: "u2", Kind: agent.ItemUser, Text: "Why did keymap tests fail on macOS?"},
			{ID: "t2", Kind: agent.ItemTool, Title: "go test ./internal/keymap/...", Failed: true, Text: "--- FAIL: TestModKey"},
			{ID: "a2", Kind: agent.ItemAgent, Text: "Always normalize modifier keys via NormalizeMod before matching."},
		},
	}
	s2 := agent.Snapshot{
		ID:       "s-history",
		Provider: agent.Codex,
		Cwd:      proj,
		Title:    "Historical Release Fix",
		Status:   agent.StatusDone,
		Items: []agent.Item{
			{ID: "hu1", Kind: agent.ItemUser, Text: "Why did swift build fail in sandbox?"},
			{ID: "ha1", Kind: agent.ItemAgent, Text: "Run go tool mygo build -skip-dmg outside sandbox so clang ModuleCache is writable."},
		},
	}
	r.core.replace([]agent.Snapshot{s1, s2})
	m.Refresh()
	m.Select("s-active")

	var prompts []string
	m.predictors = map[agent.Provider]Predictor{
		agent.Codex: func(_ context.Context, prompt string, _ []string) (string, error) {
			if !strings.Contains(prompt, "Distill ONE") {
				return "", nil
			}
			prompts = append(prompts, prompt)
			return `{"title":"mygo build 需绕开沙箱","category":"build","content":"场景：本地构建 macOS 包时。\n根因：沙箱阻止写入 clang ModuleCache。\n规范：使用 go tool mygo build -skip-dmg 并放行沙箱。","tags":["#Build","mygo","build"],"paths":["/etc/passwd","internal/desktop/**"]}`, nil
		},
		agent.Claude: func(_ context.Context, prompt string, _ []string) (string, error) {
			if !strings.Contains(prompt, "Distill ONE") {
				return "", nil
			}
			prompts = append(prompts, prompt)
			return `{"title":"快捷键需经 NormalizeMod 归一","category":"convention","content":"场景：处理跨平台快捷键。\n根因：macOS/Linux 修饰键不一致。\n规范：统一调用 NormalizeMod。","tags":["keymap"],"paths":["internal/keymap/**"]}`, nil
		},
	}

	tt := newTester(t, m)

	// 1. Open Knowledge Base modal and pick the NON-active historical session from the dropdown.
	m.OpenMemoryHub()
	tt.Frame()
	if err := tt.Click(locales.MemoryDistillPick()); err != nil {
		t.Fatalf("open distill session picker: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Historical Release Fix · codex"); err != nil {
		t.Fatalf("pick historical session from dropdown: %v", err)
	}
	tt.Frame()

	if !m.memDlg.adding {
		t.Fatal("expected structured distill to open add form")
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "clang ModuleCache") {
		t.Fatalf("expected prompt from Historical Release Fix, got %+v", prompts)
	}
	if m.memDlg.title != "mygo build 需绕开沙箱" || m.memDlg.category != config.MemoryCategoryBuildTest {
		t.Fatalf("unexpected distilled title/category: %q / %q", m.memDlg.title, m.memDlg.category)
	}
	if m.memDlg.tagsText != "build, mygo" || m.memDlg.pathsText != "internal/desktop/**" {
		t.Fatalf("unexpected normalized tags/paths: tags=%q paths=%q", m.memDlg.tagsText, m.memDlg.pathsText)
	}

	// Close modal, then click the 1-click "Distill to Knowledge Base" icon on reply a2 in the transcript.
	m.memDlg.open = false
	m.resetMemoryForm()
	tt.Frame()

	if err := tt.Click(locales.ReplySaveToKB() + " a2"); err != nil {
		t.Fatalf("click reply save-to-KB icon: %v", err)
	}
	tt.Frame()

	if !m.memDlg.open || !m.memDlg.adding {
		t.Fatalf("expected reply distill to open KB modal & prefilled form: open=%v adding=%v", m.memDlg.open, m.memDlg.adding)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "NormalizeMod") || strings.Contains(prompts[1], "Unrelated question") {
		t.Fatalf("expected reply distill prompt scoped to turn a2 only, got:\n%s", prompts[1])
	}
	if m.memDlg.title != "快捷键需经 NormalizeMod 归一" || m.memDlg.category != config.MemoryCategoryConvention || m.memDlg.pathsText != "internal/keymap/**" {
		t.Fatalf("unexpected reply distilled form: %+v", m.memDlg)
	}
}
