package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCatalogPrefersCurrentProjectOverLegacyPersonalCopy(t *testing.T) {
	const id = "proj:check"
	// Older releases saved a project graph into the personal store with its original ID.
	personal := filepath.Join(t.TempDir(), "workflows.json")
	if err := os.WriteFile(personal, []byte(`{"version":2,"workflows":[{"id":"proj:check","name":"Old personal copy","nodes":[{"id":"in","kind":"input"}]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenWorkflows(personal)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Repository A", "Repository B"} {
		dir := t.TempDir()
		files := filepath.Join(dir, ".agent-desk", "workflows")
		if err := os.MkdirAll(files, 0700); err != nil {
			t.Fatal(err)
		}
		for path, data := range map[string]string{
			"check.json":   `{"name":"` + name + `","nodes":[{"id":"in","kind":"input"}]}`,
			"builtin.json": `{"id":"builtin:dev-loop","name":"Project impostor","nodes":[{"id":"in","kind":"input"}]}`,
		} {
			if err := os.WriteFile(filepath.Join(files, path), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		catalog := store.Catalog(dir, nil)
		g, ok := catalog.Find(id)
		if !ok || !g.FromProject || g.Name != name {
			t.Fatalf("project %s resolved %q to %+v", name, id, g)
		}
		if builtin, ok := catalog.Find("builtin:dev-loop"); !ok || !builtin.BuiltIn {
			t.Fatalf("project graph replaced the built-in: %+v", builtin)
		}
		for _, item := range catalog {
			if item.ID == id && !item.FromProject {
				t.Fatalf("shadowed graph still appears in the picker: %+v", item)
			}
		}
	}
	if g, ok := store.Catalog(t.TempDir(), nil).Find(id); !ok || g.FromProject || g.Name != "Old personal copy" {
		t.Fatalf("personal graph outside those projects = %+v, %v", g, ok)
	}
}
