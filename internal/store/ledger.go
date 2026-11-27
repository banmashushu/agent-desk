package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"sync"
	"time"
)

const ledgerVersion = 1

// RedemptionState is where the use of a reset credit stands.
type RedemptionState string

const (
	// StatePending means the request may have reached the server but its
	// answer was not recorded: the outcome is unknown until retried with the
	// same key.
	StatePending RedemptionState = "pending"
	// StateDone means the server's answer was recorded.
	StateDone RedemptionState = "done"
)

// Redemption is one use of a reset credit.
type Redemption struct {
	CreditID   string          `json:"creditId"`
	Key        string          `json:"key"`
	State      RedemptionState `json:"state"`
	Outcome    string          `json:"outcome,omitempty"`
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt time.Time       `json:"finishedAt,omitzero"`
}

type ledgerFile struct {
	Version     int                   `json:"version"`
	Redemptions map[string]Redemption `json:"redemptions"`
}

// Ledger records uses of reset credits so that an answer lost to a crash
// can be retried with the same idempotency key, never with a new one. It is
// safe for concurrent use.
type Ledger struct {
	path string
	now  func() time.Time

	mu      sync.Mutex
	records map[string]Redemption
}

// OpenLedger reads the ledger at path, or starts an empty one.
func OpenLedger(path string, now func() time.Time) (*Ledger, error) {
	l := &Ledger{path: path, now: now, records: map[string]Redemption{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: read ledger: %w", err)
	}
	var f ledgerFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("store: ledger %s is corrupt: %w", path, err)
	}
	if f.Version > ledgerVersion {
		return nil, fmt.Errorf("store: ledger %s is from a newer agent-desk (version %d)", path, f.Version)
	}
	for id, r := range f.Redemptions {
		l.records[id] = r
	}
	return l, nil
}

// Begin records that a credit is about to be used and returns the key to use
// it with, on disk before it returns. A credit already pending keeps its key;
// newKey makes one otherwise.
func (l *Ledger) Begin(creditID string, newKey func() string) (Redemption, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.records[creditID]; ok && r.State == StatePending {
		return r, nil
	}
	r := Redemption{CreditID: creditID, Key: newKey(), State: StatePending, StartedAt: l.now()}
	next := l.withRecord(r)
	if err := l.save(next); err != nil {
		return Redemption{}, err
	}
	l.records = next
	return r, nil
}

// Finish records the server's answer for a credit's use.
func (l *Ledger) Finish(creditID, outcome string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.records[creditID]
	if !ok {
		return fmt.Errorf("store: no redemption of %s to finish", creditID)
	}
	r.State, r.Outcome, r.FinishedAt = StateDone, outcome, l.now()
	next := l.withRecord(r)
	if err := l.save(next); err != nil {
		return err
	}
	l.records = next
	return nil
}

// Get returns the record of a credit.
func (l *Ledger) Get(creditID string) (Redemption, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.records[creditID]
	return r, ok
}

// Pending returns the uses whose outcome is unknown, oldest first.
func (l *Ledger) Pending() []Redemption {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Redemption
	for _, r := range l.records {
		if r.State == StatePending {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// withRecord returns a copy of the records with r set.
func (l *Ledger) withRecord(r Redemption) map[string]Redemption {
	next := make(map[string]Redemption, len(l.records)+1)
	for id, rec := range l.records {
		next[id] = rec
	}
	next[r.CreditID] = r
	return next
}

func (l *Ledger) save(records map[string]Redemption) error {
	data, err := json.MarshalIndent(ledgerFile{Version: ledgerVersion, Redemptions: records}, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode ledger: %w", err)
	}
	return WriteFileAtomic(l.path, data)
}
