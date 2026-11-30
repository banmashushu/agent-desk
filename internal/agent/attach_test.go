package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWithFilesListsWhatTheAgentReads(t *testing.T) {
	if WithFiles("hi", nil) != "hi" {
		t.Fatal("text without files changed")
	}
	got := WithFiles("Look", []string{"/a/b.go", "/c d/e.pdf"})
	want := "Look\n\nAttached files:\n- /a/b.go\n- /c d/e.pdf"
	if got != want {
		t.Fatalf("got %q", got)
	}
	if !strings.HasPrefix(WithFiles("", []string{"/x"}), "Attached files:") {
		t.Fatal("a message of files only starts with a blank line")
	}
}

func TestSplitImagesKeepsSmallImagesOnly(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	small, big, text := write("a.PNG", 10), write("b.jpg", 100), write("c.txt", 1)
	folder := filepath.Join(dir, "d.png")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "gone.webp")
	images, others := SplitImages([]string{small, big, text, folder, missing}, 50)
	if len(images) != 1 || images[0] != small {
		t.Fatalf("images = %v", images)
	}
	if len(others) != 4 || others[0] != big || others[3] != missing {
		t.Fatalf("others = %v", others)
	}
	if images, _ := SplitImages([]string{big}, 0); len(images) != 1 {
		t.Fatal("no cap still capped")
	}
	if ImageType("x.jpeg") != "image/jpeg" || ImageType("x.heic") != "" {
		t.Fatal("image types are wrong")
	}
}
