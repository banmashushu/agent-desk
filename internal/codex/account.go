package codex

// Window is one rate-limit window of the Codex plan.
type Window struct {
	// UsedPercent is how much of the window is used, 0 to 100.
	UsedPercent float64
	// WindowDurationMins is the window's length: 300 for five hours, 10080
	// for a week; 0 when the server does not say.
	WindowDurationMins int
	// ResetsAt is when the window resets, in Unix seconds; 0 when unknown.
	ResetsAt int64
}

// Snapshot is the state of the plan's main rate limits.
type Snapshot struct {
	LimitID  string
	PlanType string
	// Primary and Secondary are the plan's windows; either may be nil.
	Primary   *Window
	Secondary *Window
	// ReachedType names the limit that was reached, or "" when none was.
	ReachedType string
}

// CreditStatus is the state of a reset credit.
type CreditStatus string

const (
	CreditAvailable CreditStatus = "available"
	CreditRedeeming CreditStatus = "redeeming"
	CreditRedeemed  CreditStatus = "redeemed"
	CreditUnknown   CreditStatus = "unknown"
)

// ResetCredit is a banked reset: one use restores the plan's windows.
type ResetCredit struct {
	ID        string
	ResetType string
	Status    CreditStatus
	GrantedAt int64
	// ExpiresAt is when the credit can no longer be used, in Unix seconds;
	// nil when it does not expire.
	ExpiresAt   *int64
	Title       string
	Description string
}

// ResetCredits are the account's banked resets.
type ResetCredits struct {
	AvailableCount int
	// Listed means the server sent the credits' details. Without them only
	// AvailableCount is known, and Credits says nothing about any credit.
	Listed  bool
	Credits []ResetCredit
}

// Complete reports whether Credits holds every usable credit: the server
// sent the details, and did not cap the list below AvailableCount. Only a
// complete list can show that a credit is gone.
func (r ResetCredits) Complete() bool {
	return r.Listed && len(r.Credits) >= r.AvailableCount
}

// RateLimits is the answer to account/rateLimits/read.
type RateLimits struct {
	Snapshot     Snapshot
	ResetCredits ResetCredits
}

// Outcome is the result of using a reset credit.
type Outcome string

const (
	// OutcomeReset means the credit was used and the windows were reset.
	OutcomeReset Outcome = "reset"
	// OutcomeNothingToReset means no window needed a reset; the credit stays.
	OutcomeNothingToReset Outcome = "nothingToReset"
	// OutcomeNoCredit means the account had no credit to use.
	OutcomeNoCredit Outcome = "noCredit"
	// OutcomeAlreadyRedeemed means this idempotency key already reset.
	OutcomeAlreadyRedeemed Outcome = "alreadyRedeemed"
)

func (o Outcome) known() bool {
	switch o {
	case OutcomeReset, OutcomeNothingToReset, OutcomeNoCredit, OutcomeAlreadyRedeemed:
		return true
	}
	return false
}

// Wire shapes of the app server, which uses null for absent values.

type wireWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins *int    `json:"windowDurationMins"`
	ResetsAt           *int64  `json:"resetsAt"`
}

type wireSnapshot struct {
	LimitID              *string     `json:"limitId"`
	PlanType             *string     `json:"planType"`
	Primary              *wireWindow `json:"primary"`
	Secondary            *wireWindow `json:"secondary"`
	RateLimitReachedType *string     `json:"rateLimitReachedType"`
}

type wireCredit struct {
	ID          string  `json:"id"`
	ResetType   string  `json:"resetType"`
	Status      string  `json:"status"`
	GrantedAt   int64   `json:"grantedAt"`
	ExpiresAt   *int64  `json:"expiresAt"`
	Title       *string `json:"title"`
	Description *string `json:"description"`
}

type wireRateLimits struct {
	RateLimits   wireSnapshot `json:"rateLimits"`
	ResetCredits *struct {
		AvailableCount int `json:"availableCount"`
		// Credits is null when the server sent only the count.
		Credits *[]wireCredit `json:"credits"`
	} `json:"rateLimitResetCredits"`
}

func (w *wireWindow) toWindow() *Window {
	if w == nil {
		return nil
	}
	return &Window{UsedPercent: w.UsedPercent, WindowDurationMins: deref(w.WindowDurationMins), ResetsAt: deref(w.ResetsAt)}
}

func (w wireSnapshot) toSnapshot() Snapshot {
	return Snapshot{
		LimitID:     deref(w.LimitID),
		PlanType:    deref(w.PlanType),
		Primary:     w.Primary.toWindow(),
		Secondary:   w.Secondary.toWindow(),
		ReachedType: deref(w.RateLimitReachedType),
	}
}

func (w wireRateLimits) toRateLimits() RateLimits {
	out := RateLimits{Snapshot: w.RateLimits.toSnapshot()}
	if w.ResetCredits == nil {
		return out
	}
	out.ResetCredits.AvailableCount = w.ResetCredits.AvailableCount
	if w.ResetCredits.Credits == nil {
		return out
	}
	out.ResetCredits.Listed = true
	out.ResetCredits.Credits = make([]ResetCredit, 0, len(*w.ResetCredits.Credits))
	for _, c := range *w.ResetCredits.Credits {
		out.ResetCredits.Credits = append(out.ResetCredits.Credits, ResetCredit{
			ID:          c.ID,
			ResetType:   c.ResetType,
			Status:      CreditStatus(c.Status),
			GrantedAt:   c.GrantedAt,
			ExpiresAt:   c.ExpiresAt,
			Title:       deref(c.Title),
			Description: deref(c.Description),
		})
	}
	return out
}

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
