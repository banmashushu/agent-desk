package config

import (
	"path/filepath"
	"testing"
)

func TestSuggestionsRoundTripAndDismiss(t *testing.T) {
	path := filepath.Join(t.TempDir(), "suggestions.json")
	s, err := OpenSuggestions(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Set("s1", "tk-1", "Run the full test suite next.", false)
	s.Set("s2", "tk-2", "", true)

	reopened, err := OpenSuggestions(path)
	if err != nil {
		t.Fatal(err)
	}
	tk, text, dismissed, ok := reopened.Get("s1")
	if !ok || tk != "tk-1" || text != "Run the full test suite next." || dismissed {
		t.Fatalf("s1 = (%q, %q, %v, %v)", tk, text, dismissed, ok)
	}
	tk, text, dismissed, ok = reopened.Get("s2")
	if !ok || tk != "tk-2" || text != "" || !dismissed {
		t.Fatalf("s2 = (%q, %q, %v, %v)", tk, text, dismissed, ok)
	}
}
