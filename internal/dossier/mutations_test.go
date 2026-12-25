package dossier

import (
	"errors"
	"testing"

	"agent-desk/internal/config"
	"agent-desk/internal/todos"
)

func TestDossierMutationsAndHumanLock(t *testing.T) {
	st := Open(t.TempDir())
	d, err := st.Save(TaskDossier{
		Facts: WorkingFacts{Goal: "Diagnose checkout timeout"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. AddSource infers platform and deduplicates by URI.
	src, err := st.AddSource(d.ID, SourceRef{
		URI:     "https://acme.atlassian.net/browse/PAY-91",
		Summary: "Checkout 504",
	})
	if err != nil {
		t.Fatal(err)
	}
	if src.Platform != todos.PlatformJira {
		t.Fatalf("expected jira platform, got %q", src.Platform)
	}
	src2, err := st.AddSource(d.ID, SourceRef{
		URI:     "https://acme.atlassian.net/browse/PAY-91",
		Summary: "Checkout 504 with stack trace",
	})
	if err != nil {
		t.Fatal(err)
	}
	if src2.ID != src.ID || src2.Summary != "Checkout 504 with stack trace" {
		t.Fatalf("expected deduplicated source update, got %+v", src2)
	}

	// 2. Hypothesis -> human promotes to VerifiedByHuman confirmed fact -> agent cannot downgrade it.
	hyp, err := st.RecordFact(d.ID, RecordFactRequest{
		Statement:      "Missing index on payments.created_at",
		Confirmed:      false,
		ProducedByStep: "s1",
	})
	if err != nil {
		t.Fatal(err)
	}
	promoted, err := st.PromoteHypothesis(d.ID, hyp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !promoted.VerifiedByHuman {
		t.Fatal("expected promoted fact to be VerifiedByHuman")
	}
	if _, err := st.RecordFact(d.ID, RecordFactRequest{
		Statement:      "Missing index on payments.created_at",
		Confirmed:      false,
		ProducedByStep: "s2",
	}); !errors.Is(err, ErrHumanLocked) {
		t.Fatalf("expected ErrHumanLocked when agent tries to downgrade human fact, got %v", err)
	}

	// 3. Human Decision cannot be overwritten by an agent.
	if _, err := st.AddDecision(d.ID, DecisionRecord{
		Topic:     "Migration",
		Decision:  "Online CONCURRENTLY index only",
		DecidedBy: "human",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddDecision(d.ID, DecisionRecord{
		Topic:     "Migration",
		Decision:  "Drop and recreate table",
		DecidedBy: "agent:s2",
	}); !errors.Is(err, ErrHumanLocked) {
		t.Fatalf("expected ErrHumanLocked when agent overwrites human decision, got %v", err)
	}

	// 4. Memory candidates deduplicate and mark accepted.
	cand, err := st.ProposeMemory(d.ID, MemoryCandidate{
		Category: config.MemoryCategoryPitfall,
		Title:    "Use CONCURRENTLY on payments table",
		Content:  "Always create indexes concurrently to avoid checkout lock.",
	})
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := st.MarkMemoryAccepted(d.ID, cand.ID)
	if err != nil || !accepted.Accepted {
		t.Fatalf("MarkMemoryAccepted: %+v, err=%v", accepted, err)
	}
}
