//go:build !windows

package gitx

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestUntrackedLinksAndPipesAreNotRead(t *testing.T) {
	g, repo := testGit(t), newRepo(t)
	secret := filepath.Join(t.TempDir(), "secret")
	write(t, secret, "do not show\n")
	if err := os.Symlink(secret, filepath.Join(repo, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(repo, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	ch, err := g.Changes(ctxT(t), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ch.Patch, "do not show") {
		t.Fatal("a link's target was read")
	}
	for _, f := range ch.Files {
		if f.Path == "link.txt" && !f.Binary {
			t.Fatalf("link = %+v", f)
		}
	}
}
