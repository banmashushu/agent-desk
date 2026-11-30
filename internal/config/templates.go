package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"

	"agent-desk/internal/store"
)

const (
	maxTemplates     = 50
	maxTemplateName  = 60
	maxTemplateText  = 8000
	templatesVersion = 1
)

// Template is a workflow the user wrote: {task} in its text stands for the
// task in the composer.
type Template struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

var (
	// ErrBadTemplate is returned for a template without a name or text,
	// or with too much of either, and for too many templates.
	ErrBadTemplate = errors.New("config: a template needs a short name and some text")
	// ErrTemplatesUnreadable is returned for changes to templates whose
	// file could not be read: writing would lose what it holds.
	ErrTemplatesUnreadable = errors.New("config: the templates file could not be read, so it is left as it is")
)

// Templates keeps the user's workflow templates, in a private file of
// their own. It is safe for concurrent use.
type Templates struct {
	path string

	mu   sync.Mutex
	list []Template
	// broken is set when the file could not be read.
	broken bool
}

// OpenTemplates reads the templates at path; a missing file is none.
func OpenTemplates(path string) (*Templates, error) {
	t := &Templates{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		t.broken = true
		return t, fmt.Errorf("config: read %s: %w", path, err)
	}
	var f struct {
		Templates []Template `json:"templates"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.broken = true
		return t, fmt.Errorf("config: %s is unreadable: %w", path, err)
	}
	for _, tm := range f.Templates {
		if valid(tm) && len(t.list) < maxTemplates {
			t.list = append(t.list, tm)
		}
	}
	return t, nil
}

// List returns the templates, in the order the user added them.
func (t *Templates) List() []Template {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.list)
}

// Add keeps another template.
func (t *Templates) Add(tm Template) error {
	tm = Template{Name: strings.TrimSpace(tm.Name), Text: strings.TrimSpace(tm.Text)}
	if !valid(tm) {
		return ErrBadTemplate
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.broken {
		return ErrTemplatesUnreadable
	}
	if len(t.list) >= maxTemplates {
		return ErrBadTemplate
	}
	return t.saveLocked(append(slices.Clone(t.list), tm))
}

// Delete drops the template at index i.
func (t *Templates) Delete(i int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.broken {
		return ErrTemplatesUnreadable
	}
	if i < 0 || i >= len(t.list) {
		return fmt.Errorf("config: no template %d", i)
	}
	return t.saveLocked(slices.Delete(slices.Clone(t.list), i, i+1))
}

// Broken reports whether the file could not be read.
func (t *Templates) Broken() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.broken
}

func valid(tm Template) bool {
	name, text := strings.TrimSpace(tm.Name), strings.TrimSpace(tm.Text)
	return name != "" && text != "" && len([]rune(name)) <= maxTemplateName && len(text) <= maxTemplateText
}

func (t *Templates) saveLocked(next []Template) error {
	data, err := json.MarshalIndent(map[string]any{"version": templatesVersion, "templates": next}, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode templates: %w", err)
	}
	if err := store.WriteFileAtomic(t.path, data); err != nil {
		return fmt.Errorf("config: save templates: %w", err)
	}
	t.list = next
	return nil
}

// Fill puts task into a template's text: in place of {task}, or after the
// text when it has none.
func Fill(text, task string) string {
	if strings.Contains(text, "{task}") {
		return strings.ReplaceAll(text, "{task}", task)
	}
	return text + "\n\n" + task
}
