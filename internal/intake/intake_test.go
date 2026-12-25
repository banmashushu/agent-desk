package intake

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
)

func TestIntakeAutoClusterOptionAPrepAndSplitMove(t *testing.T) {
	tmp := t.TempDir()
	goRepo := filepath.Join(tmp, "repo")
	_ = os.MkdirAll(filepath.Join(goRepo, ".git"), 0o700)
	_ = os.WriteFile(filepath.Join(goRepo, "go.mod"), []byte("module example.com/orders\n"), 0o600)

	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(tmp, "dossiers"))
	cat := blocks.NewMemoryCatalog()

	eng := New(Options{
		Todos:    todoSt,
		Dossiers: dStore,
		Catalog:  cat,
		Planner:  &blocks.Planner{Catalog: cat},
		Providers: func() []agent.Provider {
			return []agent.Provider{agent.Claude, agent.Codex}
		},
		DefaultCwd: func() string { return goRepo },
		RunReadOnlyAI: func(_ context.Context, prompt string) (string, error) {
			if strings.Contains(prompt, "READ-ONLY pre-analysis") {
				return `{"summary":"订单导出 504 超时已汇聚企微与 Jira PROJ-1428，建议先只读定位根因。","facts":["PROJ-1428 反馈 30 天大区间导出报 504"],"questions":["是否需要兼容旧版导出接口？"]}`, nil
			}
			return `{"matchId":"","reason":""}`, nil
		},
	})

	// 1. Signal #1 arrives from WeCom mentioning PROJ-1428 -> creates Case #1 & runs Option A read-only prep!
	res1, err := eng.IngestAndPrep(context.Background(), Signal{
		Title:       "测试反馈订单导出偶现 504，刚提了 PROJ-1428",
		Platform:    todos.PlatformWeCom,
		ChannelName: "订单研发群",
		SenderName:  "QA小王",
		RawSnippet:  "大时间区间导出订单报表报 504 超时，见 PROJ-1428",
	})
	if err != nil {
		t.Fatalf("IngestAndPrep #1: %v", err)
	}
	if res1.Merged {
		t.Fatal("first signal should create a new Case, not merge")
	}
	if res1.Case.PrepStatus != todos.PrepReady {
		t.Fatalf("expected PrepReady after Option A prep, got %q", res1.Case.PrepStatus)
	}
	if !strings.Contains(res1.Case.PrepSummary, "504") {
		t.Fatalf("expected AI pre-analysis summary persisted, got %q", res1.Case.PrepSummary)
	}
	plan1, ok, err := dStore.LoadPlan(res1.Dossier.ID)
	if err != nil || !ok || plan1.Status != dossier.PlanProposed || len(plan1.Steps) == 0 {
		t.Fatalf("expected proposed ExecutionPlan draft ready for human approval, got ok=%v err=%v plan=%+v", ok, err, plan1)
	}

	// 2. Signal #2 arrives from Jira for the SAME PROJ-1428 -> automatically clusters into Case #1!
	res2, err := eng.IngestAndPrep(context.Background(), Signal{
		Title:      "Jira PROJ-1428: Export orders 504 timeout",
		Platform:   todos.PlatformJira,
		Permalink:  "https://acme.atlassian.net/browse/PROJ-1428",
		RawSnippet: "30-day range times out after 30s in production.",
	})
	if err != nil {
		t.Fatalf("IngestAndPrep #2: %v", err)
	}
	if !res2.Merged || res2.Case.ID != res1.Case.ID {
		t.Fatalf("expected signal #2 to cluster into Case #1 (%s), got merged=%v id=%s", res1.Case.ID, res2.Merged, res2.Case.ID)
	}
	if res2.Case.UnreadSignals != 1 {
		t.Fatalf("expected UnreadSignals=1 on Case #1, got %d", res2.Case.UnreadSignals)
	}
	if len(res2.Dossier.Sources) != 2 {
		t.Fatalf("expected 2 aggregated sources in Case #1 dossier, got %d: %+v", len(res2.Dossier.Sources), res2.Dossier.Sources)
	}

	// 3. Human splits source #2 out into an independent Case #2.
	splitCase, err := eng.SplitSource(res1.Case.ID, res2.Source.ID)
	if err != nil {
		t.Fatalf("SplitSource: %v", err)
	}
	if splitCase.ID == res1.Case.ID {
		t.Fatal("SplitSource must create a distinct Case")
	}
	d1After, _, _ := dStore.Get(res1.Dossier.ID)
	if len(d1After.Sources) != 1 {
		t.Fatalf("expected Case #1 back to 1 source after split, got %d", len(d1After.Sources))
	}

	// 4. Human moves that source back from Case #2 into Case #1.
	d2, _, _ := dStore.Get(splitCase.DossierID)
	if len(d2.Sources) == 0 {
		t.Fatal("expected split Case #2 to hold the moved source")
	}
	if err := eng.MoveSource(splitCase.ID, d2.Sources[0].ID, res1.Case.ID); err != nil {
		t.Fatalf("MoveSource: %v", err)
	}
	d1MergedBack, _, _ := dStore.Get(res1.Dossier.ID)
	if len(d1MergedBack.Sources) != 2 {
		t.Fatalf("expected Case #1 to have 2 sources after MoveSource, got %d", len(d1MergedBack.Sources))
	}
}

func TestIntakeAutoConsolidateExistingDuplicates(t *testing.T) {
	tmp := t.TempDir()
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(tmp, "dossiers"))
	cat := blocks.NewMemoryCatalog()

	// Seed two pre-existing unmerged items about PROJ-777 + one unrelated item.
	a, _ := todoSt.Save(todos.Item{
		Title:    "Slack: POS-777 checkout tax rounding error",
		Status:   todos.StatusTodo,
		Category: todos.CategoryDev,
		Source:   todos.Source{Platform: todos.PlatformSlack, ChannelName: "#pos-bugs", RawSnippet: "Tax off by 1 cent on POS-777"},
	})
	_, _ = todoSt.Save(todos.Item{
		Title:    "Jira POS-777: Tax rounding mismatch",
		Status:   todos.StatusInbox,
		Category: todos.CategoryDev,
		Source:   todos.Source{Platform: todos.PlatformJira, Permalink: "https://acme.atlassian.net/browse/POS-777"},
	})
	_, _ = todoSt.Save(todos.Item{
		Title:    "Upgrade Go to 1.27.5",
		Status:   todos.StatusTodo,
		Category: todos.CategoryOps,
	})

	eng := New(Options{
		Todos:    todoSt,
		Dossiers: dStore,
		Catalog:  cat,
		Planner:  &blocks.Planner{Catalog: cat},
	})

	mergedCount, touched, err := eng.ConsolidateExisting(context.Background())
	if err != nil {
		t.Fatalf("ConsolidateExisting: %v", err)
	}
	if mergedCount != 1 || len(touched) != 1 || touched[0] != a.ID {
		t.Fatalf("expected 1 auto-merge into %s, got merged=%d touched=%v", a.ID, mergedCount, touched)
	}
	remaining := todoSt.List()
	if len(remaining) != 2 {
		t.Fatalf("expected 2 remaining Cases after auto-consolidation, got %d: %+v", len(remaining), remaining)
	}
	mergedItem, _ := todoSt.ByID(a.ID)
	d, ok, err := dStore.Get(mergedItem.DossierID)
	if err != nil || !ok || len(d.Sources) != 2 {
		t.Fatalf("expected merged dossier to hold both sources, got ok=%v err=%v sources=%+v", ok, err, d.Sources)
	}
}
