//go:build snapshot

package view

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"agent-desk/internal/app"
)

// TestSnapshot renders the window with demo data to PNG files for a visual
// check. Run with: SNAPSHOT_DIR=/tmp/shots go test -tags snapshot -run TestSnapshot ./internal/view
func TestSnapshot(t *testing.T) {
	dir := os.Getenv("SNAPSHOT_DIR")
	if dir == "" {
		t.Skip("SNAPSHOT_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		// A fresh model per image, so one image's scroll state cannot leak into the next.
		m := NewModel(app.NewDemo(time.Now))
		tt := ui.NewTesterWith(m.Root, 1280, 820, ui.TesterOptions{Dark: dark})
		tt.Advance(2 * time.Second)
		name := "light.png"
		if dark {
			name = "dark.png"
		}
		writePNG(t, filepath.Join(dir, name), tt)
	}
}

func writePNG(t *testing.T, path string, tt *ui.Tester) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
