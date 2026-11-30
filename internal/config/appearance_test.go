package config

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppearanceDefaultsToClaudesSizes(t *testing.T) {
	var a Appearance
	if a.UISize() != 14 || a.ChatSize() != 16 || a.Font != "" {
		t.Fatalf("defaults: ui %v, chat %v, font %q", a.UISize(), a.ChatSize(), a.Font)
	}
	a = Appearance{FontSize: 3, ChatFontSize: 99}
	if a.UISize() != MinFontSize || a.ChatSize() != MaxFontSize {
		t.Fatalf("clamped: ui %v, chat %v", a.UISize(), a.ChatSize())
	}
}

func TestAppearanceIsSavedAndChecked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, _ := Open(path)
	next := s.Get()
	next.Appearance = Appearance{Font: "Helvetica Neue", FontSize: 13, ChatFontSize: 17}
	if err := s.Save(next); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.Get().Appearance != next.Appearance {
		t.Fatalf("read back = %+v", again.Get().Appearance)
	}
	for _, bad := range []string{"Evil\nFont", strings.Repeat("x", 200)} {
		next.Appearance.Font = bad
		if err := s.Save(next); !errors.Is(err, ErrBadFont) {
			t.Errorf("font %q saved: %v", bad, err)
		}
	}
}
