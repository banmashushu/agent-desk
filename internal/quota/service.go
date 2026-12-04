package quota

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/claude"
	"agent-desk/internal/codex"
	"agent-desk/internal/notify"
	"agent-desk/internal/store"
)

var (
	// ErrNoCodex is returned when Codex is not connected.
	ErrNoCodex = errors.New("quota: Codex is not connected")
	// ErrNoLedger is returned when there is no ledger to record a use in.
	ErrNoLedger = errors.New("quota: no ledger to record the reset in")
	// ErrRedeemInProgress is returned while a reset credit is being used.
	ErrRedeemInProgress = errors.New("quota: a reset credit is already being used")
	// ErrCardNotUsable is returned for a credit that is not listed as usable.
	ErrCardNotUsable = errors.New("quota: this reset credit cannot be used now")
)

// CodexAccount is the part of the Codex client the service uses.
type CodexAccount interface {
	RateLimits(ctx context.Context) (codex.RateLimits, error)
	ConsumeResetCredit(ctx context.Context, creditID, idempotencyKey string) (codex.Outcome, error)
}

// ClaudeSource reads Claude's quota.
type ClaudeSource interface {
	Fetch(ctx context.Context) (Snapshot, error)
}

// Ledger records uses of reset credits; see store.Ledger.
type Ledger interface {
	Begin(creditID string, newKey func() string) (store.Redemption, error)
	Finish(creditID, outcome string) error
	Get(creditID string) (store.Redemption, bool)
	Pending() []store.Redemption
}

// Options configures a Service. Sources may be nil when that agent is not
// set up; without a Ledger, reset credits cannot be used.
type Options struct {
	Codex       CodexAccount
	Claude      ClaudeSource
	Antigravity ClaudeSource
	Ledger      Ledger
	Now         func() time.Time
	NewKey      func() string
	Logger      *slog.Logger
}

// Service holds agents' quota. It is safe for concurrent use. Its lock
// is never held across network calls or disk writes.
type Service struct {
	opts    Options
	changes notify.Notifier

	mu          sync.Mutex
	codex       Snapshot
	claude      Snapshot
	antigravity Snapshot
	limitID     string
	credits []codex.ResetCredit
	// redeeming is the credit being used, or "" when none is.
	redeeming string
	// used are credits this run used up, hidden whatever later reads say.
	used map[string]bool
	// gen grows each time a use ends, so a read begun before it is dropped.
	gen int
	seq int
}

// NewService returns a service with nothing read yet.
func NewService(opts Options) *Service {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.NewKey == nil {
		opts.NewKey = randomKey
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Service{
		opts:        opts,
		codex:       Snapshot{Provider: agent.Codex, Configured: opts.Codex != nil},
		claude:      Snapshot{Provider: agent.Claude, Configured: opts.Claude != nil},
		antigravity: Snapshot{Provider: agent.Antigravity, Configured: opts.Antigravity != nil},
		used:        map[string]bool{},
	}
}

// Snapshots returns Codex's quota, then Claude's, then Antigravity's (when configured).
func (s *Service) Snapshots() []Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Snapshot{s.codex.clone(), s.claude.clone()}
	if s.opts.Antigravity != nil {
		out = append(out, s.antigravity.clone())
	}
	return out
}

// Subscribe calls fn after the quota changes.
func (s *Service) Subscribe(fn func()) (cancel func()) { return s.changes.Subscribe(fn) }

// Refresh reads every configured agent's quota, side by side, then notifies.
func (s *Service) Refresh(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); s.refreshCodex(ctx) }()
	go func() { defer wg.Done(); s.refreshClaude(ctx) }()
	go func() { defer wg.Done(); s.refreshAntigravity(ctx) }()
	wg.Wait()
	s.changes.Notify()
}

// ApplyCodexUpdate merges the sparse update Codex pushes after a turn:
// windows it leaves out stay, and an update of another limit is ignored.
func (s *Service) ApplyCodexUpdate(snap codex.Snapshot) {
	s.mu.Lock()
	if snap.LimitID != "" && s.limitID != "" && snap.LimitID != s.limitID {
		s.mu.Unlock()
		return
	}
	s.codex.Windows = mergeWindows(s.codex.Windows, codexWindows(snap))
	if snap.PlanType != "" {
		s.codex.Plan = snap.PlanType
	}
	s.codex.Available = true
	s.codex.UpdatedAt = s.opts.Now()
	s.mu.Unlock()
	s.changes.Notify()
}

// ApplyClaudeUpdate takes the usage windows a Claude session reported. It
// runs on the session's reading goroutine and does not block.
func (s *Service) ApplyClaudeUpdate(rl claude.RateLimits) {
	update := claudeWindows(rl)
	if len(update) == 0 {
		return
	}
	s.mu.Lock()
	s.claude.Windows = mergeWindows(s.claude.Windows, update)
	s.claude.Configured, s.claude.Available, s.claude.Failed = true, true, false
	s.claude.UpdatedAt = s.opts.Now()
	s.mu.Unlock()
	s.changes.Notify()
}

func (s *Service) refreshCodex(ctx context.Context) {
	if s.opts.Codex == nil {
		return
	}
	s.mu.Lock()
	gen := s.gen
	s.mu.Unlock()
	rl, err := s.opts.Codex.RateLimits(ctx)
	s.mu.Lock()
	if err != nil {
		s.opts.Logger.Warn("quota: reading Codex rate limits failed", "error", err)
		s.codex.Failed = true
		s.mu.Unlock()
		return
	}
	if gen != s.gen {
		// A use of a credit ended while this read was out: it may predate it.
		s.mu.Unlock()
		return
	}
	s.limitID = rl.Snapshot.LimitID
	s.codex.Windows = codexWindows(rl.Snapshot)
	s.codex.Plan = rl.Snapshot.PlanType
	if rl.ResetCredits.Listed {
		s.credits = rl.ResetCredits.Credits
	}
	var settled []string
	if rl.ResetCredits.Complete() {
		settled = s.vanishedPending()
	}
	s.codex.Cards = codexCards(s.credits, s.cardState)
	s.codex.Available, s.codex.Failed = true, false
	s.codex.UpdatedAt = s.opts.Now()
	s.mu.Unlock()
	s.settle(settled)
}

func (s *Service) refreshClaude(ctx context.Context) {
	if s.opts.Claude == nil {
		return
	}
	snap, err := s.opts.Claude.Fetch(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.opts.Logger.Warn("quota: reading Claude usage failed", "error", err)
		s.claude.Failed = true
		return
	}
	if snap.Plan != "" {
		s.claude.Plan = snap.Plan
	}
	s.claude.Windows = snap.Windows
	s.claude.Available, s.claude.Failed = true, false
	s.claude.UpdatedAt = s.opts.Now()
}

func (s *Service) refreshAntigravity(ctx context.Context) {
	if s.opts.Antigravity == nil {
		return
	}
	snap, err := s.opts.Antigravity.Fetch(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.opts.Logger.Warn("quota: reading Antigravity usage failed", "error", err)
		s.antigravity.Failed = true
		return
	}
	s.antigravity.Plan = snap.Plan
	s.antigravity.Windows = mergeAntigravityUpdate(s.antigravity.Windows, snap.Windows, snap.disabled, s.opts.Now())
	s.antigravity.Available, s.antigravity.Failed = true, false
	s.antigravity.UpdatedAt = s.opts.Now()
}

// mergeAntigravityWindows protects the complete 4-bucket Antigravity CLI
// summary (Gemini 5h/weekly + Claude/GPT 5h/weekly) against transient partial
// responses that drop weekly buckets, drop Gemini 5h, or return unlabeled
// OtherWindow entries. Expired windows whose reset time has already passed,
// and windows a read reports disabled, are never carried forward.
func mergeAntigravityWindows(prev, next []Window, now time.Time) []Window {
	return mergeAntigravityUpdate(prev, next, nil, now)
}

// mergeAntigravityUpdate is mergeAntigravityWindows for a read that also
// reported buckets switched off. A window left out of a read may be a
// transient gap and keeps its last unexpired reading; a window the read
// says is disabled is gone, whatever an earlier read said of it.
func mergeAntigravityUpdate(prev, next []Window, disabled []windowKey, now time.Time) []Window {
	if isCompleteAntigravitySummary(next) {
		return next
	}
	if len(prev) == 0 {
		return next
	}
	off := func(w Window) bool { return slices.Contains(disabled, keyOf(w)) }
	carried := func(w Window) bool {
		return !off(w) && (w.ResetsAt.IsZero() || w.ResetsAt.After(now))
	}
	// If prev had a full CLI summary (both 5h and weekly) and next degraded to a
	// partial IDE fallback with neither weekly nor 5h windows (e.g. only an
	// OtherWindow "Claude and GPT" 0% entry), keep prev's unexpired summary
	// windows instead of dropping Gemini 5-hour and replacing real usage.
	if isCompleteAntigravitySummary(prev) && !hasWeeklyWindow(next) && !hasFiveHourWindow(next) {
		var kept []Window
		for _, w := range prev {
			if carried(w) {
				kept = append(kept, w)
			}
		}
		if len(kept) > 0 {
			return kept
		}
	}
	// Otherwise next has some genuine windows (e.g. fresh 5h windows without
	// weekly, or partial 5h windows): preserve unexpired windows from prev that
	// next omitted (both weekly and any missing 5h bucket such as Gemini 5h).
	out := append([]Window(nil), next...)
	hasBucket := func(kind WindowKind, label string) bool {
		for _, w := range out {
			if w.Kind == kind && w.Label == label {
				return true
			}
		}
		return false
	}
	for _, w := range prev {
		if !carried(w) {
			continue
		}
		if (w.Kind == Weekly && !hasWeeklyWindow(next)) ||
			(w.Kind == FiveHour && !hasBucket(FiveHour, w.Label)) {
			out = append(out, w)
		}
	}
	return out
}

// cardState decides whether a credit shows, and how. A use under way or a
// lost answer outranks what the server says; a credit used up stays hidden.
// Callers hold s.mu.
func (s *Service) cardState(c codex.ResetCredit) (CardState, bool) {
	if c.ID == s.redeeming {
		return CardRedeeming, true
	}
	if s.used[c.ID] || c.Status == codex.CreditRedeemed {
		return 0, false
	}
	if s.opts.Ledger != nil {
		if r, ok := s.opts.Ledger.Get(c.ID); ok {
			if r.State == store.StatePending {
				return CardUnknown, true
			}
			if usedUp(codex.Outcome(r.Outcome)) {
				return 0, false
			}
		}
	}
	switch c.Status {
	case codex.CreditRedeeming:
		return CardRedeeming, true
	case codex.CreditAvailable:
		return CardAvailable, true
	default:
		return CardUnavailable, true
	}
}

// vanishedPending returns the pending uses whose credit a complete list no
// longer offers: the server settled them. Callers hold s.mu.
func (s *Service) vanishedPending() []string {
	if s.opts.Ledger == nil {
		return nil
	}
	offered := map[string]bool{}
	for _, c := range s.credits {
		if c.Status != codex.CreditRedeemed {
			offered[c.ID] = true
		}
	}
	var out []string
	for _, r := range s.opts.Ledger.Pending() {
		if !offered[r.CreditID] && r.CreditID != s.redeeming {
			out = append(out, r.CreditID)
		}
	}
	return out
}

// settle records the uses the server settled. It writes to disk, so it runs
// without the lock.
func (s *Service) settle(ids []string) {
	for _, id := range ids {
		if err := s.opts.Ledger.Finish(id, "settledByServer"); err != nil {
			s.opts.Logger.Warn("quota: recording a settled reset failed", "error", err)
		}
	}
}

// usedUp reports whether an outcome means the credit is gone.
func usedUp(o codex.Outcome) bool {
	return o == codex.OutcomeReset || o == codex.OutcomeAlreadyRedeemed
}

func randomKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
