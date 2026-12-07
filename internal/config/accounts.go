package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-desk/internal/agent"
)

// Account represents one named credential profile for an AI provider (e.g.
// "Company" vs "Personal") allowing 1-click switching when quota runs low.
type Account struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Provider  agent.Provider `json:"provider"`
	ConfigDir string         `json:"configDir,omitempty"`
	ExtraEnv  []string       `json:"extraEnv,omitempty"`
	Active    bool           `json:"active,omitempty"`
}

// AccountsStore persists multi-account entries per provider in ~/.agent-desk/accounts.json.
type AccountsStore struct {
	mu       sync.Mutex
	path     string
	accounts []Account
}

// NewMemoryAccountsStore creates an in-memory multi-account store.
func NewMemoryAccountsStore() *AccountsStore {
	return &AccountsStore{}
}

// OpenAccounts loads or initializes ~/.agent-desk/accounts.json.
func OpenAccounts(path string) (*AccountsStore, error) {
	st := &AccountsStore{path: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return st, nil
	}
	if err := json.Unmarshal(raw, &st.accounts); err != nil {
		return nil, err
	}
	return st, nil
}

// List returns all configured accounts.
func (s *AccountsStore) List() []Account {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.accounts)
}

// ForProvider returns all accounts belonging to provider p.
func (s *AccountsStore) ForProvider(p agent.Provider) []Account {
	var out []Account
	for _, a := range s.List() {
		if a.Provider == p {
			out = append(out, a)
		}
	}
	return out
}

// ActiveFor returns the currently active account for provider p, if any.
func (s *AccountsStore) ActiveFor(p agent.Provider) (Account, bool) {
	list := s.ForProvider(p)
	for _, a := range list {
		if a.Active {
			return a, true
		}
	}
	if len(list) > 0 {
		return list[0], true
	}
	return Account{}, false
}

// NextAlternative returns another account for provider p to fail over to when
// the active account exhausts its quota.
func (s *AccountsStore) NextAlternative(p agent.Provider) (Account, bool) {
	list := s.ForProvider(p)
	if len(list) < 2 {
		return Account{}, false
	}
	for _, a := range list {
		if !a.Active {
			return a, true
		}
	}
	return Account{}, false
}

var accountIDSeq atomic.Uint64

// Save creates or updates an account and persists to disk.
func (s *AccountsStore) Save(a Account) (Account, error) {
	if strings.TrimSpace(a.Name) == "" {
		return Account{}, fmt.Errorf("account name is required")
	}
	if a.ID == "" {
		a.ID = fmt.Sprintf("acct-%d-%d", time.Now().UnixNano(), accountIDSeq.Add(1))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hasSameProv := false
	replaced := false
	for i := range s.accounts {
		if s.accounts[i].Provider == a.Provider {
			hasSameProv = true
		}
		if s.accounts[i].ID == a.ID {
			s.accounts[i] = a
			replaced = true
		}
	}
	if !replaced {
		if !hasSameProv {
			a.Active = true
		}
		s.accounts = append(s.accounts, a)
	}
	if a.Active {
		for i := range s.accounts {
			if s.accounts[i].Provider == a.Provider {
				s.accounts[i].Active = s.accounts[i].ID == a.ID
			}
		}
	}
	return a, s.saveLocked()
}

// SetActive marks accountID as the active account for provider p.
func (s *AccountsStore) SetActive(p agent.Provider, accountID string) (Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var chosen Account
	found := false
	for i := range s.accounts {
		if s.accounts[i].Provider != p {
			continue
		}
		if s.accounts[i].ID == accountID {
			s.accounts[i].Active = true
			chosen = s.accounts[i]
			found = true
		} else {
			s.accounts[i].Active = false
		}
	}
	if !found {
		return Account{}, fmt.Errorf("unknown account %q", accountID)
	}
	return chosen, s.saveLocked()
}

// Delete removes an account by ID. If the deleted account was active for its
// provider, the first remaining account of that provider is promoted to active.
func (s *AccountsStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var deletedProv agent.Provider
	wasActive := false
	for _, a := range s.accounts {
		if a.ID == id {
			deletedProv = a.Provider
			wasActive = a.Active
			break
		}
	}
	s.accounts = slices.DeleteFunc(s.accounts, func(a Account) bool { return a.ID == id })
	if wasActive && deletedProv != "" {
		hasActive := false
		firstIdx := -1
		for i := range s.accounts {
			if s.accounts[i].Provider == deletedProv {
				if firstIdx < 0 {
					firstIdx = i
				}
				if s.accounts[i].Active {
					hasActive = true
					break
				}
			}
		}
		if !hasActive && firstIdx >= 0 {
			s.accounts[firstIdx].Active = true
		}
	}
	return s.saveLocked()
}

// EnvFor returns the KEY=VALUE environment overrides for the active account of p.
func (s *AccountsStore) EnvFor(p agent.Provider) []string {
	acct, ok := s.ActiveFor(p)
	if !ok {
		return nil
	}
	var env []string
	if dir := strings.TrimSpace(acct.ConfigDir); dir != "" {
		switch p {
		case agent.Claude:
			env = append(env, "CLAUDE_CONFIG_DIR="+dir)
		case agent.Codex:
			env = append(env, "CODEX_HOME="+dir)
		default:
			env = append(env, "AGENT_DESK_ACCOUNT_DIR="+dir)
		}
	}
	env = append(env, acct.ExtraEnv...)
	return env
}

func (s *AccountsStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s.accounts, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
