package claude

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"agent-desk/internal/agent"
)

var _ agent.FileSender = (*session)(nil)

func TestUserContentPutsImagesBeforeTheText(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "a.webp")
	doc := filepath.Join(dir, "b.txt")
	webp := []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")
	if err := os.WriteFile(img, webp, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := userContent("see", []string{img, doc})
	if err != nil {
		t.Fatal(err)
	}
	blocks := got.([]map[string]any)
	src := blocks[0]["source"].(map[string]any)
	if len(blocks) != 2 || blocks[0]["type"] != "image" || src["media_type"] != "image/webp" || src["data"] != base64.StdEncoding.EncodeToString(webp) {
		t.Fatalf("blocks = %v", blocks)
	}
	if blocks[1]["text"] != agent.WithFiles("see", []string{doc}) {
		t.Fatalf("text = %v", blocks[1])
	}
	if plain, _ := userContent("hi", []string{doc}); plain != agent.WithFiles("hi", []string{doc}) {
		t.Fatalf("no images = %v", plain)
	}
	only, _ := userContent("", []string{img})
	if len(only.([]map[string]any)) != 1 {
		t.Fatalf("an image alone = %v", only)
	}
}

func TestAnImageThatCannotBeReadFailsTheSend(t *testing.T) {
	if _, _, err := imageBlock(filepath.Join(t.TempDir(), "gone.png")); err == nil {
		t.Fatal("a missing image was sent")
	}
	big := filepath.Join(t.TempDir(), "big.png")
	if err := os.WriteFile(big, make([]byte, maxImageBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := imageBlock(big); err == nil {
		t.Fatal("an image over the cap was read")
	}
	if images, others := agent.SplitImages([]string{big}, maxImageBytes); len(images) != 0 || len(others) != 1 {
		t.Fatal("an image over the cap is not sent as a file")
	}
}

func TestAnImageIsTypedByItsBytes(t *testing.T) {
	dir := t.TempDir()
	jpeg := filepath.Join(dir, "renamed.png")
	fake := filepath.Join(dir, "notes.png")
	if err := os.WriteFile(jpeg, []byte("\xff\xd8\xff\xe0 JFIF"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fake, []byte("just text"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := userContent("what?", []string{jpeg, fake})
	if err != nil {
		t.Fatal(err)
	}
	blocks := got.([]map[string]any)
	if len(blocks) != 2 || blocks[0]["source"].(map[string]any)["media_type"] != "image/jpeg" {
		t.Fatalf("blocks = %v", blocks)
	}
	if blocks[1]["text"] != agent.WithFiles("what?", []string{fake}) {
		t.Fatalf("a file that is no image is not listed: %v", blocks[1])
	}
}
