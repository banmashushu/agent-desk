package gitx

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

func TestCanonicalRepoKeyAndConcurrentWorktreeAdminOps(t *testing.T) {
	exe, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	repo := t.TempDir()
	subDir := filepath.Join(repo, "pkg", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	g := Git{
		Path: exe,
		Env: []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + t.TempDir(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_TERMINAL_PROMPT=0",
			"LC_ALL=C",
		},
	}
	ctx := ctxT(t)
	if _, err := g.run(ctx, repo, "init", "-q", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.name", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "config", "user.email", "test@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := g.run(ctx, repo, "commit", "-qm", "init"); err != nil {
		t.Fatal(err)
	}

	wts := Worktrees{Git: g, Root: filepath.Join(t.TempDir(), "wts")}
	parentWT, err := wts.Create(ctx, repo, "parent-run")
	if err != nil {
		t.Fatalf("Create parentWT: %v", err)
	}
	defer func() { _ = wts.ForceRemove(ctx, parentWT) }()

	// Main checkout, subdirectory, and linked worktree must resolve to the exact same canonical .git key.
	kRepo := canonicalRepoKey(repo)
	kSub := canonicalRepoKey(subDir)
	kWT := canonicalRepoKey(parentWT.Path)
	if kRepo == "" || kRepo != kSub || kRepo != kWT {
		t.Fatalf("canonicalRepoKey mismatch: repo=%q sub=%q wt=%q", kRepo, kSub, kWT)
	}

	// Hammer the same repository concurrently across 10 workers cutting worktrees
	// (both from main repo and from parentWT), archiving refs, merging files, and force-removing.
	const workers = 10
	var wg sync.WaitGroup
	errCh := make(chan error, workers*4)

	for i := 0; i < workers; i++ {
		workerID := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			srcDir := repo
			if workerID%2 == 1 {
				srcDir = parentWT.Path
			}
			wt, err := wts.Create(ctx, srcDir, fmt.Sprintf("worker-%d", workerID))
			if err != nil {
				errCh <- fmt.Errorf("worker %d Create: %w", workerID, err)
				return
			}
			fileName := fmt.Sprintf("w_%d.txt", workerID)
			if err := os.WriteFile(filepath.Join(wt.Path, fileName), []byte("hello\n"), 0o644); err != nil {
				errCh <- err
				return
			}
			archKey := fmt.Sprintf("arch-%d", workerID)
			if err := wts.MarkArchived(ctx, wt, archKey); err != nil {
				errCh <- fmt.Errorf("worker %d MarkArchived: %w", workerID, err)
				return
			}
			if _, err := wts.Merge(ctx, wt, parentWT.Path); err != nil {
				errCh <- fmt.Errorf("worker %d Merge: %w", workerID, err)
				return
			}
			if err := wts.ForgetArchived(ctx, wt.Repo, archKey); err != nil {
				errCh <- fmt.Errorf("worker %d ForgetArchived: %w", workerID, err)
				return
			}
			if err := wts.ForceRemove(ctx, wt); err != nil {
				errCh <- fmt.Errorf("worker %d ForceRemove: %w", workerID, err)
				return
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("concurrent worktree op failed: %v", err)
	}
}
