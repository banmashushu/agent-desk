package codex

import (
	"os"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

var _ agent.FileSender = (*thread)(nil)

func TestUserInputSendsImagesAndListsOtherFiles(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	doc := filepath.Join(dir, "spec.md")
	for _, p := range []string{img, doc} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	in := userInput("why?", []string{img, doc})
	if len(in) != 2 || in[0]["type"] != "localImage" || in[0]["path"] != img {
		t.Fatalf("input = %v", in)
	}
	if in[1]["type"] != "text" || in[1]["text"] != agent.WithFiles("why?", []string{doc}) {
		t.Fatalf("text = %v", in[1])
	}
	if only := userInput("", []string{img}); len(only) != 1 || only[0]["type"] != "localImage" {
		t.Fatalf("an image alone = %v", only)
	}
	if plain := userInput("hi", nil); len(plain) != 1 || plain[0]["text"] != "hi" {
		t.Fatalf("plain = %v", plain)
	}
}
