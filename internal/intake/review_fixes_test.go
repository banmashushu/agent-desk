package intake

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/blocks"
	"agent-desk/internal/dossier"
	"agent-desk/internal/todos"
)

func TestMergeCasesMigratesRawSourcesAndVersionedArtifactsWithoutCollision(t *testing.T) {
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(t.TempDir(), "dossiers"))
	eng := New(Options{
		Todos:    todoSt,
		Dossiers: dStore,
	})

	// Two separate Cases that both seed sources/src-seed.md with distinct raw text.
	itemA, err := todoSt.Save(todos.Item{
		Title:  "POS-777 Primary ticket",
		Status: todos.StatusTodo,
		Source: todos.Source{
			Platform:   todos.PlatformJira,
			Permalink:  "https://jira.example.com/browse/POS-777",
			RawSnippet: "RAW CONTENT FROM CASE A (primary)",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dA, err := dStore.EnsureForTodo(itemA)
	if err != nil {
		t.Fatal(err)
	}
	itemA, _ = todoSt.LinkDossier(itemA.ID, dA.ID)

	itemB, err := todoSt.Save(todos.Item{
		Title:  "POS-777 Slack escalation",
		Status: todos.StatusTodo,
		Source: todos.Source{
			Platform:   todos.PlatformSlack,
			Permalink:  "https://slack.example.com/archives/C1/p17000000001",
			RawSnippet: "RAW CONTENT FROM CASE B (slack thread)",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dB, err := dStore.EnsureForTodo(itemB)
	if err != nil {
		t.Fatal(err)
	}
	itemB, _ = todoSt.LinkDossier(itemB.ID, dB.ID)

	// Add versioned root_cause artifacts (v1 superseded by v2) and a fact citing old IDs on Case B.
	artV1, err := dStore.WriteArtifact(dB.ID, dossier.WriteArtifactRequest{
		Kind:    dossier.ArtifactRootCause,
		Title:   "Initial root cause",
		Content: "v1 hypothesis body",
	})
	if err != nil {
		t.Fatal(err)
	}
	artV2, err := dStore.WriteArtifact(dB.ID, dossier.WriteArtifactRequest{
		Kind:              dossier.ArtifactRootCause,
		Title:             "Confirmed root cause",
		Content:           "v2 confirmed SQL lock contention body",
		SupersedePrevious: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = dStore.RecordFact(dB.ID, dossier.RecordFactRequest{
		Statement:    "Deadlock happens in orders_export",
		Confirmed:    true,
		EvidenceRefs: []string{"src-seed", artV2.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	merged, err := eng.MergeCases([]string{itemA.ID, itemB.ID})
	if err != nil {
		t.Fatalf("MergeCases: %v", err)
	}

	// Old dossier B must be removed after verified migration.
	if _, exists, err := dStore.Get(dB.ID); err != nil || exists {
		t.Fatalf("expected absorbed dossier %s deleted, exists=%v err=%v", dB.ID, exists, err)
	}

	dMerged, ok, err := dStore.Get(merged.DossierID)
	if err != nil || !ok {
		t.Fatalf("load merged dossier: ok=%v err=%v", ok, err)
	}
	if len(dMerged.Sources) != 2 {
		t.Fatalf("expected 2 migrated sources, got %d: %+v", len(dMerged.Sources), dMerged.Sources)
	}
	// Verify BOTH sources read back their own exact raw text (no sources/src-seed.md collision!).
	var rawBodies []string
	var migratedSrcB dossier.SourceRef
	for _, sr := range dMerged.Sources {
		if sr.RawArtifactPath == "" {
			t.Fatalf("source %+v missing RawArtifactPath", sr)
		}
		raw, rErr := dStore.ReadSourceRaw(dMerged.ID, sr.RawArtifactPath)
		if rErr != nil {
			t.Fatalf("ReadSourceRaw(%s): %v", sr.RawArtifactPath, rErr)
		}
		rawBodies = append(rawBodies, raw)
		if strings.Contains(sr.URI, "slack.example.com") {
			migratedSrcB = sr
		}
	}
	if !slices.Contains(rawBodies, "RAW CONTENT FROM CASE A (primary)") || !slices.Contains(rawBodies, "RAW CONTENT FROM CASE B (slack thread)") {
		t.Fatalf("raw source texts collided or lost: %+v", rawBodies)
	}
	if dMerged.Sources[0].RawArtifactPath == dMerged.Sources[1].RawArtifactPath {
		t.Fatalf("expected distinct raw paths, both are %q", dMerged.Sources[0].RawArtifactPath)
	}

	// Verify versioned artifacts migrated with SupersedesID chain intact.
	if len(dMerged.Artifacts) != 2 {
		t.Fatalf("expected 2 versioned artifacts migrated, got %d", len(dMerged.Artifacts))
	}
	active := dMerged.ActiveArtifacts()
	if len(active) != 1 || active[0].Kind != dossier.ArtifactRootCause {
		t.Fatalf("expected 1 active root_cause artifact (v2 superseding v1), got %+v", active)
	}
	if active[0].ID == artV1.ID || active[0].ID == artV2.ID {
		t.Fatalf("expected fresh artifact ID after migration, got %q", active[0].ID)
	}
	if active[0].SupersedesID == "" || active[0].SupersedesID == artV1.ID {
		t.Fatalf("expected rewritten SupersedesID pointing to migrated v1, got %q", active[0].SupersedesID)
	}
	content, _, err := dStore.ReadArtifact(dMerged.ID, active[0].ID)
	if err != nil || content != "v2 confirmed SQL lock contention body" {
		t.Fatalf("ReadArtifact(migrated v2) = (%q, %v)", content, err)
	}

	// Verify EvidenceRefs on migrated fact were rewritten to the new source & artifact IDs.
	var factRefs []string
	for _, f := range dMerged.Facts.ConfirmedFacts {
		if f.Statement == "Deadlock happens in orders_export" {
			factRefs = f.EvidenceRefs
		}
	}
	if !slices.Contains(factRefs, migratedSrcB.ID) || !slices.Contains(factRefs, active[0].ID) {
		t.Fatalf("expected EvidenceRefs rewritten to [%s, %s], got %v", migratedSrcB.ID, active[0].ID, factRefs)
	}
}

func TestMoveSourceMigratesRawFile(t *testing.T) {
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(t.TempDir(), "dossiers"))
	eng := New(Options{Todos: todoSt, Dossiers: dStore})

	fromItem, _ := todoSt.Save(todos.Item{
		Title:  "Source Case",
		Status: todos.StatusTodo,
		Source: todos.Source{Platform: todos.PlatformSlack, Permalink: "https://slack.example.com/1", RawSnippet: "MOVED RAW TEXT"},
	})
	fromD, _ := dStore.EnsureForTodo(fromItem)
	fromItem, _ = todoSt.LinkDossier(fromItem.ID, fromD.ID)

	toItem, _ := todoSt.Save(todos.Item{
		Title:  "Target Case",
		Status: todos.StatusTodo,
		Source: todos.Source{Platform: todos.PlatformJira, Permalink: "https://jira.example.com/browse/POS-9", RawSnippet: "TARGET RAW TEXT"},
	})
	toD, _ := dStore.EnsureForTodo(toItem)
	toItem, _ = todoSt.LinkDossier(toItem.ID, toD.ID)

	if err := eng.MoveSource(fromItem.ID, fromD.Sources[0].ID, toItem.ID); err != nil {
		t.Fatalf("MoveSource: %v", err)
	}
	updatedTo, _, _ := dStore.Get(toD.ID)
	if len(updatedTo.Sources) != 2 {
		t.Fatalf("expected 2 sources on target, got %d", len(updatedTo.Sources))
	}
	var texts []string
	for _, sr := range updatedTo.Sources {
		raw, err := dStore.ReadSourceRaw(toD.ID, sr.RawArtifactPath)
		if err != nil {
			t.Fatalf("ReadSourceRaw(%s): %v", sr.RawArtifactPath, err)
		}
		texts = append(texts, raw)
	}
	if !slices.Contains(texts, "TARGET RAW TEXT") || !slices.Contains(texts, "MOVED RAW TEXT") {
		t.Fatalf("expected both raw texts preserved after MoveSource, got %v", texts)
	}
}

func TestPrepCaseDoesNotOverwriteRunningPlanOrPendingReplan(t *testing.T) {
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(t.TempDir(), "dossiers"))
	eng := New(Options{
		Todos:     todoSt,
		Dossiers:  dStore,
		Planner:   &blocks.Planner{Registry: blocks.NewRegistry()},
		Providers: func() []agent.Provider { return []agent.Provider{agent.Claude, agent.Codex} },
	})

	it, _ := todoSt.Save(todos.Item{
		Title:               "Fix POS-500",
		Status:              todos.StatusDoing,
		LinkedWorkflowRunID: "run-active-500",
		Source:              todos.Source{Platform: todos.PlatformJira, Permalink: "https://jira.example.com/browse/POS-500", RawSnippet: "initial"},
	})
	d, _ := dStore.EnsureForTodo(it)
	it, _ = todoSt.LinkDossier(it.ID, d.ID)

	runningPlan := dossier.ExecutionPlan{
		ID:          "plan-live",
		DossierID:   d.ID,
		Revision:    2,
		Status:      dossier.PlanRunning,
		LinkedRunID: "run-active-500",
		Steps:       []dossier.PlanStep{{ID: "s1", BlockID: blocks.BlockAnalyzeRoot, Title: "Analyze", Enabled: true, Status: dossier.StepDone}},
		PendingReplan: &dossier.ReplanDecision{
			Action:      "insert_steps",
			Reason:      "Need schema migration",
			InsertAfter: "s1",
			At:          time.Now().UTC(),
		},
	}
	if _, err := dStore.SavePlan(runningPlan); err != nil {
		t.Fatal(err)
	}

	// New incoming signal on the same ticket triggers PrepCase while run is live.
	if err := eng.PrepCase(context.Background(), it.ID); err != nil {
		t.Fatalf("PrepCase: %v", err)
	}

	// Main plan.json MUST remain untouched (PlanRunning, LinkedRunID, PendingReplan intact!).
	after, found, err := dStore.LoadPlan(d.ID)
	if err != nil || !found {
		t.Fatalf("LoadPlan: found=%v err=%v", found, err)
	}
	if after.ID != "plan-live" || after.Status != dossier.PlanRunning || after.LinkedRunID != "run-active-500" || after.PendingReplan == nil {
		t.Fatalf("PrepCase clobbered active running plan: %+v", after)
	}
	// Separate auto-prep draft should have been saved to plan_draft.json.
	draft, draftFound, err := dStore.LoadPrepDraftPlan(d.ID)
	if err != nil || !draftFound || draft.Status != dossier.PlanProposed {
		t.Fatalf("expected separate prep draft saved, found=%v err=%v draft=%+v", draftFound, err, draft)
	}
}

func TestSplitSourcePersistsExclusionAgainstConsolidateExisting(t *testing.T) {
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(t.TempDir(), "dossiers"))
	eng := New(Options{Todos: todoSt, Dossiers: dStore})

	r1, err := eng.Ingest(context.Background(), Signal{
		Title:      "POS-888 Backend implementation",
		Platform:   todos.PlatformJira,
		Permalink:  "https://jira.example.com/browse/POS-888",
		RawSnippet: "Backend work for POS-888",
	})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := eng.Ingest(context.Background(), Signal{
		Title:      "POS-888 Release notes draft",
		Platform:   todos.PlatformSlack,
		Permalink:  "https://slack.example.com/archives/C1/p1700000099",
		RawSnippet: "Please prepare release notes for POS-888",
	})
	if err != nil || !r2.Merged {
		t.Fatalf("expected initial merge on POS-888, merged=%v err=%v", r2.Merged, err)
	}

	// User manually splits the release notes source into its own Case.
	splitCase, err := eng.SplitSource(r1.Case.ID, r2.Source.ID)
	if err != nil {
		t.Fatalf("SplitSource: %v", err)
	}
	if len(todoSt.List()) != 2 {
		t.Fatalf("expected 2 cases after split, got %d", len(todoSt.List()))
	}

	// Running ConsolidateExisting must NOT undo the user's manual split!
	mergedCount, _, err := eng.ConsolidateExisting(context.Background())
	if err != nil {
		t.Fatalf("ConsolidateExisting: %v", err)
	}
	if mergedCount != 0 || len(todoSt.List()) != 2 {
		t.Fatalf("ConsolidateExisting undid manual split! mergedCount=%d cases=%d splitID=%s", mergedCount, len(todoSt.List()), splitCase.ID)
	}
}

func TestPrepCaseHydratesJiraLinkEvenWithUserNotes(t *testing.T) {
	todoSt := todos.NewMemoryStore()
	dStore := dossier.Open(filepath.Join(t.TempDir(), "dossiers"))
	resolveCalls := 0
	var gotHint string
	eng := New(Options{
		Todos:     todoSt,
		Dossiers:  dStore,
		Planner:   &blocks.Planner{Registry: blocks.NewRegistry()},
		Providers: func() []agent.Provider { return []agent.Provider{agent.Claude} },
		ResolveLink: func(_ context.Context, rawURL, userHint string) (todos.Item, error) {
			resolveCalls++
			gotHint = userHint
			return todos.Item{
				Title: "POS-901 Export timeout on 30d report",
				Notes: "Jira description: query scans full orders table without index.",
				Source: todos.Source{
					RawSnippet: "Full Jira ticket body for POS-901",
				},
			}, nil
		},
	})

	// Signal with Jira URL + user focus Notes, RawSnippet intentionally empty (not yet fetched).
	res, err := eng.IngestAndPrep(context.Background(), Signal{
		Title:      "https://jira.example.com/browse/POS-901",
		Notes:      "重点检查报表导出 SQL 索引",
		Platform:   todos.PlatformJira,
		Permalink:  "https://jira.example.com/browse/POS-901",
		RawSnippet: "",
	})
	if err != nil {
		t.Fatalf("IngestAndPrep: %v", err)
	}
	if resolveCalls != 1 {
		t.Fatalf("expected ResolveLink called once, got %d", resolveCalls)
	}
	if gotHint != "重点检查报表导出 SQL 索引" {
		t.Fatalf("expected user notes passed as hint, got %q", gotHint)
	}
	d, _, _ := dStore.Get(res.Dossier.ID)
	if len(d.Sources) == 0 || !d.Sources[0].Hydrated || !strings.Contains(d.Sources[0].Summary, "query scans full orders table") {
		t.Fatalf("expected hydrated Jira summary stored on source, got %+v", d.Sources)
	}
}
