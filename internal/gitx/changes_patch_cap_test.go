package gitx

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangesCapsUntrackedAndUnstagedPatchesAtMaxPatch(t *testing.T) {
	g, repo := testGit(t), newRepo(t)

	// Create a large tracked unstaged modification plus several large untracked files
	// whose combined diff far exceeds maxPatch (512 KiB).
	line := strings.Repeat("x", 100) + "\n"
	write(t, filepath.Join(repo, "a.txt"), strings.Repeat(line, 2500)) // ~250 KiB unstaged tracked diff
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("untracked-%02d.txt", i)
		write(t, filepath.Join(repo, name), strings.Repeat(line, 2000)) // ~200 KiB each (~1.2 MiB total)
	}

	ch, err := g.Changes(ctxT(t), repo, "HEAD")
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if !ch.Truncated {
		t.Fatal("expected Truncated=true when combined patches exceed maxPatch")
	}
	if len(ch.Patch) > maxPatch {
		t.Fatalf("len(Patch) = %d, want <= %d", len(ch.Patch), maxPatch)
	}
	if len(ch.UnstagedPatch) > maxPatch {
		t.Fatalf("len(UnstagedPatch) = %d, want <= %d", len(ch.UnstagedPatch), maxPatch)
	}

	// All 6 untracked files must still be listed, with later ones marked PatchTruncated.
	untrackedCount := 0
	truncatedCount := 0
	for _, f := range ch.Files {
		if f.Untracked {
			untrackedCount++
			if f.PatchTruncated {
				truncatedCount++
			}
		}
	}
	if untrackedCount != 6 {
		t.Fatalf("listed untracked files = %d, want 6", untrackedCount)
	}
	if truncatedCount == 0 {
		t.Fatal("expected at least one untracked file to have PatchTruncated=true after hitting maxPatch")
	}
}
