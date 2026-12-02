package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTemplatesAreKeptPrivately(t *testing.T) {
	path := filepath.Join(t.TempDir(), "templates.json")
	ts, err := OpenTemplates(path)
	if err != nil || len(ts.List()) != 0 {
		t.Fatalf("a missing file = %v, %v", ts.List(), err)
	}
	if err := ts.Add(Template{Name: " Review ", Text: " Review {task} carefully "}); err != nil {
		t.Fatal(err)
	}
	ts.Add(Template{Name: "Tests", Text: "Write tests"})
	again, err := OpenTemplates(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.List(); len(got) != 2 || got[0] != (Template{Name: "Review", Text: "Review {task} carefully"}) {
		t.Fatalf("read back = %+v", got)
	}
	if err := again.Delete(0); err != nil || len(again.List()) != 1 || again.List()[0].Name != "Tests" {
		t.Fatalf("delete = %v, %+v", err, again.List())
	}
	if err := again.Delete(5); err == nil {
		t.Fatal("deleted a template that is not there")
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %o", info.Mode().Perm())
		}
	}
}

func TestBadTemplatesAreRefused(t *testing.T) {
	ts, _ := OpenTemplates(filepath.Join(t.TempDir(), "templates.json"))
	for _, tm := range []Template{{Name: "", Text: "x"}, {Name: "x", Text: "  "}, {Name: strings.Repeat("n", 61), Text: "x"}, {Name: "x", Text: strings.Repeat("t", 8001)}} {
		if err := ts.Add(tm); !errors.Is(err, ErrBadTemplate) {
			t.Errorf("Add(%d-rune name, %d-byte text) = %v", len([]rune(tm.Name)), len(tm.Text), err)
		}
	}
	for i := 0; i < maxTemplates; i++ {
		ts.Add(Template{Name: "n", Text: "t"})
	}
	if err := ts.Add(Template{Name: "one more", Text: "t"}); !errors.Is(err, ErrBadTemplate) {
		t.Fatalf("over the limit = %v", err)
	}
}

func TestAnUnreadableTemplateFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "templates.json")
	os.WriteFile(path, []byte("{"), 0o600)
	ts, err := OpenTemplates(path)
	if err == nil || len(ts.List()) != 0 || !ts.Broken() {
		t.Fatal("a corrupt file opened")
	}
	if err := ts.Add(Template{Name: "n", Text: "t"}); !errors.Is(err, ErrTemplatesUnreadable) {
		t.Fatalf("Add over a corrupt file = %v", err)
	}
	if err := ts.Delete(0); !errors.Is(err, ErrTemplatesUnreadable) {
		t.Fatalf("Delete over a corrupt file = %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "{" {
		t.Fatal("the unreadable file was written over")
	}
	os.WriteFile(path, []byte(`{"templates":[{"name":"ok","text":"t"},{"name":"","text":"no name"}]}`), 0o600)
	if ts, _ := OpenTemplates(path); len(ts.List()) != 1 {
		t.Fatal("a template that breaks the rules was loaded")
	}
}

func TestFillPutsTheTaskIn(t *testing.T) {
	if got := Fill("Do {task}, then {task}.", "x"); got != "Do x, then x." {
		t.Fatalf("got %q", got)
	}
	if got := Fill("Review it.", "the parser"); got != "Review it.\n\nthe parser" {
		t.Fatalf("got %q", got)
	}
}
