package quota

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/codex"
	"agent-desk/internal/store"
)

var now0 = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

// fakeCodex is a CodexAccount with scripted answers.
type fakeCodex struct {
	mu        sync.Mutex
	limits    codex.RateLimits
	readErr   error
	reads     int
	consumeFn func(creditID, key string) (codex.Outcome, error)
	consumed  []string // keys used
	// readHook, when set, runs inside RateLimits with the answer it will
	// give, outside the lock: tests block it to stage a slow read.
	readHook func(codex.RateLimits)
}

func (f *fakeCodex) RateLimits(context.Context) (codex.RateLimits, error) {
	f.mu.Lock()
	f.reads++
	limits, err, hook := f.limits, f.readErr, f.readHook
	f.mu.Unlock()
	if hook != nil {
		hook(limits)
	}
	return limits, err
}

func (f *fakeCodex) ConsumeResetCredit(_ context.Context, creditID, key string) (codex.Outcome, error) {
	f.mu.Lock()
	fn := f.consumeFn
	f.consumed = append(f.consumed, key)
	f.mu.Unlock()
	if fn == nil {
		return codex.OutcomeReset, nil
	}
	return fn(creditID, key)
}

func (f *fakeCodex) setLimits(l codex.RateLimits) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limits = l
}

func (f *fakeCodex) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.consumed...)
}

func codexLimits(credits ...codex.ResetCredit) codex.RateLimits {
	return codex.RateLimits{
		Snapshot: codex.Snapshot{
			LimitID: "codex", PlanType: "self_serve_business_prolite",
			Primary: &codex.Window{UsedPercent: 55, WindowDurationMins: 10080, ResetsAt: now0.Add(54 * time.Hour).Unix()},
		},
		ResetCredits: codex.ResetCredits{AvailableCount: len(credits), Listed: true, Credits: credits},
	}
}

func credit(id string, expiresIn time.Duration) codex.ResetCredit {
	return codex.ResetCredit{
		ID: id, Status: codex.CreditAvailable, Title: "Full reset",
		ExpiresAt: ptr(now0.Add(expiresIn).Unix()),
	}
}

// fakeClaude is a ClaudeSource.
type fakeClaude struct {
	snap Snapshot
	err  error
}

func (f fakeClaude) Fetch(context.Context) (Snapshot, error) { return f.snap, f.err }

var errOffline = errors.New("offline")

func newService(t *testing.T, cx CodexAccount, cl ClaudeSource) (*Service, *store.Ledger) {
	t.Helper()
	ledger, err := store.OpenLedger(filepath.Join(t.TempDir(), "ledger.json"), func() time.Time { return now0 })
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	svc := NewService(Options{
		Codex:  cx,
		Claude: cl,
		Ledger: ledger,
		Now:    func() time.Time { return now0 },
		NewKey: func() string { n++; return "key-" + string(rune('0'+n)) },
	})
	return svc, ledger
}

func snapshotOf(t *testing.T, s *Service, p agent.Provider) Snapshot {
	t.Helper()
	for _, snap := range s.Snapshots() {
		if snap.Provider == p {
			return snap
		}
	}
	t.Fatalf("no snapshot for %s", p)
	return Snapshot{}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// failingLedger is a Ledger whose writes fail.
type failingLedger struct {
	*store.Ledger
	beginErr, finishErr error
}

func (f failingLedger) Begin(id string, newKey func() string) (store.Redemption, error) {
	if f.beginErr != nil {
		return store.Redemption{}, f.beginErr
	}
	return f.Ledger.Begin(id, newKey)
}

func (f failingLedger) Finish(id, outcome string) error {
	if f.finishErr != nil {
		return f.finishErr
	}
	return f.Ledger.Finish(id, outcome)
}

func newServiceWith(t *testing.T, cx CodexAccount, ledger Ledger) *Service {
	t.Helper()
	return NewService(Options{Codex: cx, Ledger: ledger, Now: func() time.Time { return now0 }})
}

func openTestLedger(t *testing.T) *store.Ledger {
	t.Helper()
	l, err := store.OpenLedger(filepath.Join(t.TempDir(), "ledger.json"), func() time.Time { return now0 })
	if err != nil {
		t.Fatal(err)
	}
	return l
}
