package gitx

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func listCheckpointRefs(t *testing.T, g Git, repo string) []string {
	t.Helper()
	out, err := g.run(ctxT(t), repo, "for-each-ref", "--format=%(refname)", checkpointRefPrefix)
	if err != nil {
		t.Fatalf("for-each-ref: %v", err)
	}
	var refs []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line != "" {
			refs = append(refs, line)
		}
	}
	slices.Sort(refs)
	return refs
}

func saveCheckpointAt(t *testing.T, g Git, repo, sessionID, turnID string, at time.Time) string {
	t.Helper()
	ts := at.UTC().Format(time.RFC3339)
	timedGit := g.withEnv("GIT_COMMITTER_DATE="+ts, "GIT_AUTHOR_DATE="+ts)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte(turnID+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ref, err := timedGit.SaveCheckpoint(ctxT(t), repo, sessionID, turnID)
	if err != nil {
		t.Fatalf("SaveCheckpoint(%s, %s): %v", sessionID, turnID, err)
	}
	return ref
}

func TestPruneCheckpointsByMaxAgeAndKeepMax(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)

	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	origNow := checkpointNow
	checkpointNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { checkpointNow = origNow })

	// Prevent auto-prune during setup so we can test explicit PruneCheckpoints behavior.
	root, err := g.Root(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	checkpointPruneMu.Lock()
	checkpointPruneState[root] = checkpointPruneTracker{lastPrune: fixedNow, saves: 0}
	checkpointPruneMu.Unlock()

	refOld1 := saveCheckpointAt(t, g, repo, "s1", "t-old-45d", fixedNow.Add(-45*24*time.Hour))
	refOld2 := saveCheckpointAt(t, g, repo, "s1", "t-old-35d", fixedNow.Add(-35*24*time.Hour))
	refRecent1 := saveCheckpointAt(t, g, repo, "s1", "t-recent-10d", fixedNow.Add(-10*24*time.Hour))
	refRecent2 := saveCheckpointAt(t, g, repo, "s2", "t-recent-2d", fixedNow.Add(-2*24*time.Hour))
	refRecent3 := saveCheckpointAt(t, g, repo, "s2", "t-recent-1h", fixedNow.Add(-1*time.Hour))

	headBefore, err := g.run(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	// Prune by maxAge (30 days): should remove only the 2 old checkpoints.
	pruned, err := g.PruneCheckpoints(ctx, repo, 10, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("PruneCheckpoints(maxAge): %v", err)
	}
	if pruned != 2 {
		t.Fatalf("pruned = %d, want 2", pruned)
	}
	got := listCheckpointRefs(t, g, repo)
	wantAfterAge := []string{refRecent1, refRecent2, refRecent3}
	slices.Sort(wantAfterAge)
	if !slices.Equal(got, wantAfterAge) {
		t.Fatalf("remaining after maxAge prune = %v, want %v (old refs %s, %s should be pruned)", got, wantAfterAge, refOld1, refOld2)
	}

	// Prune by keepMax (keep newest 2): should remove refRecent1 (10d old) and keep 2d & 1h.
	pruned, err = g.PruneCheckpoints(ctx, repo, 2, 0)
	if err != nil {
		t.Fatalf("PruneCheckpoints(keepMax): %v", err)
	}
	if pruned != 1 {
		t.Fatalf("pruned = %d, want 1", pruned)
	}
	got = listCheckpointRefs(t, g, repo)
	wantAfterCap := []string{refRecent2, refRecent3}
	slices.Sort(wantAfterCap)
	if !slices.Equal(got, wantAfterCap) {
		t.Fatalf("remaining after keepMax prune = %v, want %v", got, wantAfterCap)
	}

	// Verify kept checkpoints are still restorable and HEAD was untouched.
	if err := g.RestoreCheckpoint(ctx, repo, refRecent2); err != nil {
		t.Fatalf("RestoreCheckpoint(%s): %v", refRecent2, err)
	}
	if content := readT(t, filepath.Join(repo, "a.txt")); content != "t-recent-2d\n" {
		t.Fatalf("restored a.txt = %q, want t-recent-2d", content)
	}
	headAfter, err := g.run(ctx, repo, "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(headAfter) != strings.TrimSpace(headBefore) {
		t.Fatalf("HEAD changed during prune: before=%q after=%q", headBefore, headAfter)
	}

	// Non-positive limits are a safe no-op.
	if n, err := g.PruneCheckpoints(ctx, repo, 0, 0); err != nil || n != 0 {
		t.Fatalf("PruneCheckpoints(0, 0) = (%d, %v), want (0, nil)", n, err)
	}
}

func TestSaveCheckpointAutoPrunesStaleRefs(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	ctx := ctxT(t)

	fixedNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	origNow := checkpointNow
	checkpointNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { checkpointNow = origNow })

	root, err := g.Root(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	// Suppress auto-prune while seeding a 60-day-old checkpoint.
	checkpointPruneMu.Lock()
	checkpointPruneState[root] = checkpointPruneTracker{lastPrune: fixedNow, saves: 0}
	checkpointPruneMu.Unlock()
	staleRef := saveCheckpointAt(t, g, repo, "s-old", "t-stale", fixedNow.Add(-60*24*time.Hour))

	// Reset tracker so the next SaveCheckpoint triggers automatic best-effort pruning.
	checkpointPruneMu.Lock()
	delete(checkpointPruneState, root)
	checkpointPruneMu.Unlock()

	freshRef := saveCheckpointAt(t, g, repo, "s-new", "t-fresh", fixedNow.Add(-1*time.Minute))

	got := listCheckpointRefs(t, g, repo)
	if slices.Contains(got, staleRef) {
		t.Fatalf("stale ref %q was not auto-pruned; remaining=%v", staleRef, got)
	}
	if !slices.Contains(got, freshRef) {
		t.Fatalf("fresh ref %q missing after auto-prune; remaining=%v", freshRef, got)
	}
}
