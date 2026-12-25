package desktop

import (
	"strings"
	"testing"

	"agent-desk/internal/blocks"
	"agent-desk/internal/dossier"
	"agent-desk/internal/mcpserver"
)

func TestWorkspaceControlPlaneDossierIsolationAndCRUD(t *testing.T) {
	dStore := dossier.Open(t.TempDir())
	d1, err := dStore.Save(dossier.TaskDossier{Facts: dossier.WorkingFacts{Goal: "Task A"}})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := dStore.Save(dossier.TaskDossier{Facts: dossier.WorkingFacts{Goal: "Task B"}})
	if err != nil {
		t.Fatal(err)
	}

	cp := newWorkspaceControlPlane(&engine{})
	cp.attachDossier(dStore, blocks.NewRegistry())
	cp.bindSessionDossier("sess-a", d1.ID, "run-a", "s1")
	cp.bindSessionDossier("sess-b", d2.ID, "run-b", "s1")

	if cp.HasDossier("sess-unbound") {
		t.Fatal("unbound session must not report HasDossier")
	}
	if !cp.HasDossier("sess-a") {
		t.Fatal("sess-a must report HasDossier")
	}

	// Write artifact & fact on sess-a; sess-b must never see them.
	art, err := cp.DossierWriteArtifact("sess-a", "root_cause", "Root Cause A", "Index missing", "# Full A", "text/markdown")
	if err != nil {
		t.Fatalf("DossierWriteArtifact: %v", err)
	}
	if _, err := cp.DossierRecordFact("sess-a", "Fact A", true, []string{"file.go:10"}); err != nil {
		t.Fatalf("DossierRecordFact: %v", err)
	}
	if _, err := cp.DossierProposeMemory("sess-a", "pitfall", "Lesson A", "Do X"); err != nil {
		t.Fatalf("DossierProposeMemory: %v", err)
	}

	outA, err := cp.DossierRead("sess-a", "overview", "", "")
	if err != nil || !strings.Contains(outA, "Fact A") || !strings.Contains(outA, "Root Cause A") {
		t.Fatalf("sess-a overview = %q, err=%v", outA, err)
	}
	fullA, err := cp.DossierRead("sess-a", "", art.ID, "")
	if err != nil || !strings.Contains(fullA, "# Full A") {
		t.Fatalf("sess-a read artifact = %q, err=%v", fullA, err)
	}

	// Cross-task isolation: sess-b cannot read sess-a's artifact ID or facts.
	outB, err := cp.DossierRead("sess-b", "overview", "", "")
	if err != nil || strings.Contains(outB, "Fact A") || !strings.Contains(outB, "Task B") {
		t.Fatalf("sess-b leaked Task A data: %q, err=%v", outB, err)
	}
	if _, err := cp.DossierRead("sess-b", "", art.ID, ""); err == nil {
		t.Fatal("sess-b unexpectedly read sess-a artifact")
	}
}

func TestWorkspaceControlPlanePlanProposeReplanRecordsQuestionsAndPending(t *testing.T) {
	dStore := dossier.Open(t.TempDir())
	d, err := dStore.Save(dossier.TaskDossier{Facts: dossier.WorkingFacts{Goal: "Diagnose timeout"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = dStore.SavePlan(dossier.ExecutionPlan{
		ID:        "plan-1",
		DossierID: d.ID,
		Revision:  1,
		Status:    dossier.PlanRunning,
		Steps: []dossier.PlanStep{
			{ID: "s1", BlockID: blocks.BlockAnalyzeRoot, Title: "Analyze", Enabled: true, Status: dossier.StepRunning},
			{ID: "s2", BlockID: blocks.BlockImplCode, Title: "Code", DependsOn: []string{"s1"}, Enabled: true, Status: dossier.StepPending},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	cp := newWorkspaceControlPlane(&engine{})
	cp.attachDossier(dStore, blocks.NewRegistry())
	cp.bindSessionDossier("sess-1", d.ID, "run-1", "s1")

	res, err := cp.PlanProposeReplan("sess-1", mcpserver.PlanReplanInput{
		Action:    "replace_remaining",
		Reason:    "Missing DB index in prod; skip coding and draft ops reply",
		Questions: []string{"Should we also post the SQL to Jira PROJ-1428?"},
		NewSteps: []mcpserver.PlanReplanStepInput{
			{BlockID: blocks.BlockDeliverReply, Title: "Draft Ops Reply", Goal: "Write DBA SQL"},
		},
	})
	if err != nil {
		t.Fatalf("PlanProposeReplan: %v", err)
	}
	if !res.Accepted || res.Status != "pending_approval" {
		t.Fatalf("unexpected result: %+v", res)
	}

	plan, ok, err := dStore.LoadPlan(d.ID)
	if err != nil || !ok || plan.PendingReplan == nil {
		t.Fatalf("expected PendingReplan saved on plan, got ok=%v err=%v plan=%+v", ok, err, plan)
	}
	if plan.PendingReplan.InsertAfter != "s1" || len(plan.PendingReplan.NewSteps) != 1 {
		t.Fatalf("unexpected pending replan: %+v", plan.PendingReplan)
	}
	latestDossier, _, _ := dStore.Get(d.ID)
	if len(latestDossier.Facts.OpenQuestions) != 1 {
		t.Fatalf("expected clarifying question persisted on dossier, got %+v", latestDossier.Facts.OpenQuestions)
	}
}
