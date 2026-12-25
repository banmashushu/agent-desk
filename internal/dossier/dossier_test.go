package dossier

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/todos"
)

func TestStorePersistenceAndCorruptGuard(t *testing.T) {
	dir := t.TempDir()
	st := Open(dir)

	item := todos.Item{
		ID:         "todo-1",
		Title:      "Fix 504 timeout on order export",
		Notes:      "Occurs on large date ranges",
		ProjectDir: "/repo/orders",
		Checklist: []todos.SubTask{
			{ID: "c1", Title: "Do not change public API"},
		},
		Source: todos.Source{
			Platform:    todos.PlatformJira,
			Permalink:   "https://jira.example.com/browse/PROJ-1428",
			SenderName:  "alice",
			ChannelName: "qa-alerts",
			RawSnippet:  "Export report returns 504 after 30s.",
		},
	}

	d, err := st.EnsureForTodo(item)
	if err != nil {
		t.Fatalf("EnsureForTodo: %v", err)
	}
	if d.ID == "" || d.Facts.TaskKind != TaskBugfix {
		t.Fatalf("unexpected seeded dossier: %+v", d)
	}
	if len(d.Sources) != 1 || d.Sources[0].RawArtifactPath == "" {
		t.Fatalf("expected raw source persisted, got %+v", d.Sources)
	}

	// Re-opening from disk loads the same dossier and raw source.
	st2 := Open(dir)
	loaded, ok, err := st2.Get(d.ID)
	if err != nil || !ok {
		t.Fatalf("Get after reopen: ok=%v err=%v", ok, err)
	}
	if loaded.Facts.Goal != item.Title {
		t.Fatalf("goal mismatch: %q", loaded.Facts.Goal)
	}
	raw, err := st2.ReadSourceRaw(d.ID, loaded.Sources[0].RawArtifactPath)
	if err != nil || !strings.Contains(raw, "504") {
		t.Fatalf("ReadSourceRaw: raw=%q err=%v", raw, err)
	}

	// Corrupting dossier.json must refuse reads and refuse overwrites.
	corruptPath := filepath.Join(dir, d.ID, "dossier.json")
	if err := os.WriteFile(corruptPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	st3 := Open(dir)
	if _, _, err := st3.Get(d.ID); !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("expected ErrCorruptStore on Get, got %v", err)
	}
	if _, err := st3.Save(loaded); !errors.Is(err, ErrCorruptStore) {
		t.Fatalf("expected ErrCorruptStore on Save, got %v", err)
	}
}

func TestArtifactVersioningAndSupersedes(t *testing.T) {
	st := Open(t.TempDir())
	d, err := st.Save(TaskDossier{
		Facts: WorkingFacts{Goal: "Investigate timeout"},
	})
	if err != nil {
		t.Fatal(err)
	}

	v1, err := st.WriteArtifact(d.ID, WriteArtifactRequest{
		Kind:              ArtifactRootCause,
		Title:             "Initial hypothesis",
		Summary:           "Suspected connection pool exhaustion",
		Content:           "# v1\nMaybe pool exhaustion",
		ProducedByStep:    "s1",
		SupersedePrevious: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	v2, err := st.WriteArtifact(d.ID, WriteArtifactRequest{
		Kind:              ArtifactRootCause,
		Title:             "Confirmed root cause",
		Summary:           "Missing index idx_orders_exported_at",
		Content:           "# v2\nConfirmed missing index",
		ProducedByStep:    "s2",
		SupersedePrevious: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if v2.Revision != 2 || v2.SupersedesID != v1.ID {
		t.Fatalf("expected v2 to supersede v1, got %+v", v2)
	}

	updated, ok, err := st.Get(d.ID)
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	active := updated.ActiveArtifacts()
	if len(active) != 1 || active[0].ID != v2.ID {
		t.Fatalf("expected only v2 active, got %+v", active)
	}

	body, _, err := st.ReadArtifact(d.ID, v2.ID)
	if err != nil || !strings.Contains(body, "Confirmed missing index") {
		t.Fatalf("ReadArtifact: body=%q err=%v", body, err)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	st := Open(t.TempDir())
	if _, _, err := st.Get("../escape"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("expected ErrInvalidID, got %v", err)
	}
	if _, err := st.ReadSourceRaw("dos-123", "../../etc/passwd"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("expected ErrInvalidID on source path, got %v", err)
	}
}

func TestSaveAndLoadPlan(t *testing.T) {
	st := Open(t.TempDir())
	plan, err := st.SavePlan(ExecutionPlan{
		DossierID: "dos-plan1",
		Rationale: "Gather Jira then analyze",
		Steps: []PlanStep{
			{ID: "s1", BlockID: "gather.external-context", Title: "Gather context", Goal: "Read Jira", Enabled: true, Status: StepPending},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	st2 := Open(st.rootDir)
	loaded, ok, err := st2.LoadPlan("dos-plan1")
	if err != nil || !ok {
		t.Fatalf("LoadPlan: ok=%v err=%v", ok, err)
	}
	if loaded.ID != plan.ID || len(loaded.Steps) != 1 || loaded.Steps[0].BlockID != "gather.external-context" {
		t.Fatalf("unexpected loaded plan: %+v", loaded)
	}
}

func TestProjectContextPriorityAndBudget(t *testing.T) {
	now := time.Now()
	st := NewMemoryStore()
	d, err := st.Save(TaskDossier{
		Workspace: WorkspaceBinding{ProjectDir: "/repo/app", Branch: "fix/timeout"},
		Facts: WorkingFacts{
			Goal:        "Fix 504 export timeout",
			TaskKind:    TaskBugfix,
			Constraints: []string{"Keep backward compatibility"},
			Decisions: []DecisionRecord{
				{ID: "dec-1", Topic: "Scope", Decision: "Patch SQL only", DecidedBy: "human", At: now},
			},
			ConfirmedFacts: []FactItem{
				{ID: "f1", Statement: "Query scans full orders table", EvidenceRefs: []string{"src-1"}, UpdatedAt: now},
			},
			Hypotheses: []FactItem{
				{ID: "h1", Statement: "Might also affect CSV export", UpdatedAt: now},
			},
			OpenQuestions: []OpenQuestion{
				{ID: "q1", Question: "Need backfill?"},
			},
		},
		Sources: []SourceRef{
			{ID: "src-1", Platform: todos.PlatformJira, URI: "https://jira/PROJ-1", Summary: "Export fails after 30s"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.WriteArtifact(d.ID, WriteArtifactRequest{
		Kind:              ArtifactRootCause,
		Title:             "Old root cause",
		Summary:           "Outdated",
		Content:           "OUTDATED_CONTENT",
		SupersedePrevious: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.WriteArtifact(d.ID, WriteArtifactRequest{
		Kind:              ArtifactRootCause,
		Title:             "Final root cause",
		Summary:           "Missing composite index",
		Content:           strings.Repeat("Detailed query plan analysis. ", 200),
		SupersedePrevious: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	d, _, _ = st.Get(d.ID)

	out := ProjectContext(d, ProjectionContract{
		IncludeWorkingFacts:  true,
		IncludeSourceSummary: true,
		RequiredArtifacts:    []ArtifactKind{ArtifactRootCause},
		MaxContextTokens:     350,
		ProducesArtifact:     ArtifactCodePatch,
	}, ProjectOptions{
		StepGoal: "Add migration and index test",
		MountedSkills: []agent.Skill{
			{Name: "sql-tuning", Description: "SQL index guidelines", Path: "/skills/sql-tuning/SKILL.md"},
		},
		PinnedMemories: []config.MemoryEntry{
			{Category: config.MemoryCategoryBuildTest, Title: "Tests", Content: "Run go test -race"},
		},
		ReadArtifact: func(did, aid string) (string, error) {
			c, _, err := st.ReadArtifact(did, aid)
			return c, err
		},
	})

	for _, want := range []string{
		"Fix 504 export timeout",
		"Keep backward compatibility",
		"Patch SQL only",
		"Run go test -race",
		"sql-tuning",
		"Query scans full orders table",
		"Unverified Hypotheses",
		"Missing composite index",
		"code_patch",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("projected context missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "OUTDATED_CONTENT") {
		t.Errorf("superseded artifact leaked into projection:\n%s", out)
	}
}
