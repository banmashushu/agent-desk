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
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

// TestSnapshot renders the window to PNG files for a visual check. Run with:
// SNAPSHOT_DIR=/tmp/shots go test -tags snapshot -run TestSnapshot ./internal/view
func TestSnapshot(t *testing.T) {
	dir := os.Getenv("SNAPSHOT_DIR")
	if dir == "" {
		t.Skip("SNAPSHOT_DIR not set")
	}
	for _, dark := range []bool{false, true} {
		// A fresh model per image, so one image's scroll state cannot leak into the next.
		m := NewModel(app.NewDesk(app.NewDemo(time.Now), nil))
		tt := ui.NewTesterWith(m.Root, 1280, 820, ui.TesterOptions{Dark: dark})
		tt.Advance(2 * time.Second)
		name := "light.png"
		if dark {
			name = "dark.png"
		}
		writePNG(t, filepath.Join(dir, name), tt)
	}

	core := newFakeCore()
	core.quotas = []quota.Snapshot{
		codexQuota(card("a", quota.CardAvailable), card("b", quota.CardUnknown)),
		claudeQuota(),
	}
	m := NewModel(core)
	m.now = func() time.Time { return quotaNow }
	tt := ui.NewTester(m.Root, 1280, 820)
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "quota.png"), tt)
	if err := tt.Click(locales.QuotaCardUse()); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	writePNG(t, filepath.Join(dir, "confirm.png"), tt)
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
