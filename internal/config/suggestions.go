package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"agent-desk/internal/store"
)

const (
	suggestionsVersion = 1
	maxSuggestions     = 200
)

type suggestionRecord struct {
	TurnKey   string    `json:"turnKey"`
	Text      string    `json:"text,omitempty"`
	Dismissed bool      `json:"dismissed,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Suggestions persists the latest composer follow-up prompt suggestion per
// session so restarting Agent Desk restores the suggestion immediately without
// waiting for a cold CLI prediction.
type Suggestions struct {
	path string

	mu      sync.Mutex
	entries map[string]suggestionRecord
}

// OpenSuggestions loads cached suggestions from path; a missing file starts empty.
func OpenSuggestions(path string) (*Suggestions, error) {
	s := &Suggestions{
		path:    path,
		entries: map[string]suggestionRecord{},
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("config: read %s: %w", path, err)
	}
	var f struct {
		Version int                         `json:"version"`
		Entries map[string]suggestionRecord `json:"entries"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return s, fmt.Errorf("config: %s is unreadable: %w", path, err)
	}
	for id, rec := range f.Entries {
		if strings.TrimSpace(id) == "" || strings.TrimSpace(rec.TurnKey) == "" {
			continue
		}
		if rec.Text == "" && !rec.Dismissed {
			continue
		}
		s.entries[id] = rec
	}
	return s, nil
}

// Get returns the cached suggestion record for sessionID.
func (s *Suggestions) Get(sessionID string) (turnKey, text string, dismissed bool, ok bool) {
	if s == nil {
		return "", "", false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, found := s.entries[sessionID]
	if !found {
		return "", "", false, false
	}
	return rec.TurnKey, rec.Text, rec.Dismissed, true
}

// Set saves the latest suggestion (or dismissal) for sessionID and flushes to disk.
func (s *Suggestions) Set(sessionID, turnKey, text string, dismissed bool) {
	if s == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(turnKey) == "" {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" && !dismissed {
		return
	}
	s.mu.Lock()
	cur, exists := s.entries[sessionID]
	if exists && cur.TurnKey == turnKey && cur.Text == text && cur.Dismissed == dismissed {
		s.mu.Unlock()
		return
	}
	s.entries[sessionID] = suggestionRecord{
		TurnKey:   turnKey,
		Text:      text,
		Dismissed: dismissed,
		UpdatedAt: time.Now().UTC(),
	}
	s.pruneLocked()
	snapshot := make(map[string]suggestionRecord, len(s.entries))
	for k, v := range s.entries {
		snapshot[k] = v
	}
	s.mu.Unlock()

	if s.path == "" {
		return
	}
	payload, err := json.MarshalIndent(struct {
		Version int                         `json:"version"`
		Entries map[string]suggestionRecord `json:"entries"`
	}{
		Version: suggestionsVersion,
		Entries: snapshot,
	}, "", "  ")
	if err != nil {
		return
	}
	_ = store.WriteFileAtomic(s.path, append(payload, '\n'))
}

func (s *Suggestions) pruneLocked() {
	if len(s.entries) <= maxSuggestions {
		return
	}
	type item struct {
		id string
		at time.Time
	}
	all := make([]item, 0, len(s.entries))
	for id, rec := range s.entries {
		all = append(all, item{id: id, at: rec.UpdatedAt})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	keep := map[string]bool{}
	for _, it := range all[:maxSuggestions] {
		keep[it.id] = true
	}
	for id := range s.entries {
		if !keep[id] {
			delete(s.entries, id)
		}
	}
}
