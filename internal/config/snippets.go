package config

import (
	"crypto/rand"
	"encoding/hex"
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
	maxSnippets     = 80
	maxSnippetName  = 60
	maxSnippetText  = 8000
	snippetsVersion = 1
)

// Snippet is a reusable prompt snippet that inserts into the composer without
// auto-sending, so the user can edit or attach files before sending.
type Snippet struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Text   string `json:"text"`
	Pinned bool   `json:"pinned,omitempty"`
}

var (
	// ErrBadSnippet is returned for a snippet with empty or oversized fields.
	ErrBadSnippet = errors.New("config: a snippet needs a short name and some text")
	// ErrSnippetsUnreadable is returned when the snippets file was unreadable at startup.
	ErrSnippetsUnreadable = errors.New("config: the snippets file could not be read")
)

// Snippets persists the user's custom prompt snippets in a private JSON file.
type Snippets struct {
	path string

	mu     sync.Mutex
	list   []Snippet
	broken bool
}

// OpenSnippets loads snippets from path; a missing file starts empty.
func OpenSnippets(path string) (*Snippets, error) {
	s := &Snippets{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		s.broken = true
		return s, fmt.Errorf("config: read %s: %w", path, err)
	}
	var f struct {
		Snippets []Snippet `json:"snippets"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		s.broken = true
		return s, fmt.Errorf("config: %s is unreadable: %w", path, err)
	}
	for _, sn := range f.Snippets {
		if validSnippet(sn) && len(s.list) < maxSnippets {
			if sn.ID == "" {
				sn.ID = newSnippetID()
			}
			s.list = append(s.list, sn)
		}
	}
	return s, nil
}

// List returns all saved snippets in user order.
func (s *Snippets) List() []Snippet {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.list)
}

// Add saves a new snippet.
func (s *Snippets) Add(sn Snippet) (Snippet, error) {
	sn.Name = strings.TrimSpace(sn.Name)
	sn.Text = strings.TrimSpace(sn.Text)
	if !validSnippet(sn) {
		return Snippet{}, ErrBadSnippet
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return Snippet{}, ErrSnippetsUnreadable
	}
	if len(s.list) >= maxSnippets {
		return Snippet{}, ErrBadSnippet
	}
	if sn.ID == "" {
		sn.ID = newSnippetID()
	}
	next := append(slices.Clone(s.list), sn)
	if err := s.saveLocked(next); err != nil {
		return Snippet{}, err
	}
	return sn, nil
}

// Delete removes the snippet with id.
func (s *Snippets) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return ErrSnippetsUnreadable
	}
	i := slices.IndexFunc(s.list, func(sn Snippet) bool { return sn.ID == id })
	if i < 0 {
		return fmt.Errorf("config: no snippet %q", id)
	}
	return s.saveLocked(slices.Delete(slices.Clone(s.list), i, i+1))
}

// TogglePin flips whether snippet id is pinned to the composer quick-prompt bar.
func (s *Snippets) TogglePin(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return false, ErrSnippetsUnreadable
	}
	i := slices.IndexFunc(s.list, func(sn Snippet) bool { return sn.ID == id })
	if i < 0 {
		return false, fmt.Errorf("config: no snippet %q", id)
	}
	next := slices.Clone(s.list)
	next[i].Pinned = !next[i].Pinned
	if err := s.saveLocked(next); err != nil {
		return false, err
	}
	return next[i].Pinned, nil
}

func (s *Snippets) saveLocked(next []Snippet) error {
	body := struct {
		Version  int       `json:"version"`
		Snippets []Snippet `json:"snippets"`
	}{Version: snippetsVersion, Snippets: next}
	data, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode snippets: %w", err)
	}
	if err := store.WriteFileAtomic(s.path, data); err != nil {
		return fmt.Errorf("config: save snippets: %w", err)
	}
	s.list = next
	return nil
}

func validSnippet(sn Snippet) bool {
	return sn.Name != "" && sn.Text != "" &&
		len([]rune(sn.Name)) <= maxSnippetName && len([]rune(sn.Text)) <= maxSnippetText
}

func newSnippetID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "sn-" + hex.EncodeToString(b[:])
}
