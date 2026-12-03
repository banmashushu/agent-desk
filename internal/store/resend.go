package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// Resend is a message the user had accepted to send once a session's
// running turn stops (Edit & Resend, Send now), kept until the agent took
// it and the session's transcript holds it.
type Resend struct {
	ID    string   `json:"id"`
	Text  string   `json:"text,omitempty"`
	Files []string `json:"files,omitempty"`
	// Sent is set once the agent took the message while the transcript
	// could not be written: the record is then the only copy of the text,
	// kept until the transcript holds it. It is never sent again.
	Sent bool `json:"sent,omitempty"`
	// ItemID is the transcript row the message has, or gets when it goes:
	// sent again, it adds no second one.
	ItemID string `json:"itemId,omitempty"`
}

// Resends are written apart from the index, one small file per session in
// resend/<id>.json, so a message is on disk before the user is told it was
// taken, without waiting on the session's own writes.

func (s *Sessions) resendPath(id string) (string, error) {
	if !validID.MatchString(id) {
		return "", fmt.Errorf("store: bad session ID %q", id)
	}
	return filepath.Join(s.dir, "resend", id+".json"), nil
}

// Resends are session id's messages waiting to go, oldest first.
func (s *Sessions) Resends(id string) ([]Resend, error) {
	s.resendMu.Lock()
	defer s.resendMu.Unlock()
	return s.readResendsLocked(id)
}

func (s *Sessions) readResendsLocked(id string) ([]Resend, error) {
	path, err := s.resendPath(id)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: read %s: %w", path, err)
	}
	var out []Resend
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("store: %s unreadable: %w", path, err)
	}
	return out, nil
}

func (s *Sessions) writeResendsLocked(id string, list []Resend) error {
	path, err := s.resendPath(id)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("store: remove %s: %w", path, err)
		}
		return nil
	}
	data, err := json.Marshal(list)
	if err != nil {
		return fmt.Errorf("store: encode resends: %w", err)
	}
	return WriteFileAtomic(path, data)
}

// AddResend durably adds r to session id's waiting messages: once it
// returns nil, r survives a crash.
func (s *Sessions) AddResend(id string, r Resend) error {
	_, err := s.KeepResend(id, r)
	return err
}

// KeepResend is AddResend, reporting whether it made the record: false
// when one with r's ID was there already, which it leaves as it was.
func (s *Sessions) KeepResend(id string, r Resend) (created bool, err error) {
	if r.ID == "" {
		return false, errors.New("store: a resend needs an ID")
	}
	s.resendMu.Lock()
	defer s.resendMu.Unlock()
	list, err := s.readResendsLocked(id)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(list, func(x Resend) bool { return x.ID == r.ID }) {
		return false, nil
	}
	r.Files = slices.Clone(r.Files)
	if err := s.writeResendsLocked(id, append(list, r)); err != nil {
		return false, err
	}
	return true, nil
}

// RemoveResend forgets session id's waiting message rid, as once it went out
// or the user dropped it. Forgetting one that is not there is no error.
func (s *Sessions) RemoveResend(id, rid string) error {
	s.resendMu.Lock()
	defer s.resendMu.Unlock()
	list, err := s.readResendsLocked(id)
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(slices.Clone(list), func(x Resend) bool { return x.ID == rid })
	if len(kept) == len(list) {
		return nil
	}
	return s.writeResendsLocked(id, kept)
}

// MarkResendSent notes that session id's waiting message rid was taken by
// the agent, though the transcript does not hold it yet.
func (s *Sessions) MarkResendSent(id, rid string) error {
	s.resendMu.Lock()
	defer s.resendMu.Unlock()
	list, err := s.readResendsLocked(id)
	if err != nil {
		return err
	}
	next := slices.Clone(list)
	found := false
	for i := range next {
		if next[i].ID == rid {
			next[i].Sent, found = true, true
		}
	}
	if !found {
		return nil
	}
	return s.writeResendsLocked(id, next)
}

// DropResends forgets all of session id's waiting messages.
func (s *Sessions) DropResends(id string) error {
	s.resendMu.Lock()
	defer s.resendMu.Unlock()
	return s.writeResendsLocked(id, nil)
}
