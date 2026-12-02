package desktop

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/alerts"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

// notice is a system notification.
type notice struct {
	ID, Title, Body string
}

// alerter tells the user, while agent-desk is in the background, about
// agents waiting for a yes and sessions that finished, and keeps the Dock
// badge on the count of actions waiting. It looks on a goroutine of its
// own, so the engine, which pokes it, never waits on the system.
type alerter struct {
	sessions func() []agent.Snapshot
	quotas   func() []quota.Snapshot
	settings func() config.Settings
	// active reports whether agent-desk is the app in front.
	active func() bool
	// show shows a notification without waiting for it.
	show  func(notice)
	badge func(int)

	wake         chan struct{}
	watcher      alerts.Watcher
	quotaWatcher alerts.QuotaWatcher
	lastBadge    int
}

func newAlerter(sessions func() []agent.Snapshot, settings func() config.Settings) *alerter {
	return &alerter{sessions: sessions, settings: settings, wake: make(chan struct{}, 1), lastBadge: -1}
}

// poke asks for a look; pokes close together make one.
func (a *alerter) poke() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// run looks after every poke until ctx is done.
func (a *alerter) run(ctx context.Context) {
	a.look()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
			a.look()
		}
	}
}

func (a *alerter) look() {
	sessions := a.sessions()
	found := a.watcher.Look(sessions)
	if n := alerts.Waiting(sessions); n != a.lastBadge {
		a.lastBadge = n
		a.badge(n)
	}
	a.lookAtQuota()
	if len(found) == 0 || a.active() {
		return
	}
	notify := a.settings().Notify
	for _, al := range found {
		if wanted(al.Kind, notify) {
			a.show(noticeFor(al))
		}
	}
}

func wanted(k alerts.Kind, n config.Notify) bool {
	if k == alerts.Approval {
		return n.Approvals
	}
	return n.Finished
}

func noticeFor(al alerts.Alert) notice {
	title := al.Session
	if title == "" {
		title = locales.SessionUntitled()
	}
	n := notice{ID: al.ID, Body: al.Detail}
	switch al.Kind {
	case alerts.Approval:
		n.Title = locales.NotifyApproval(title)
	case alerts.Failed:
		n.Title = locales.NotifyFailed(title)
	default:
		n.Title = locales.NotifyFinished(title)
	}
	return n
}

// noticeSession is the session a notice's ID names.
func noticeSession(id string) string {
	sessionID, _, _ := strings.Cut(id, "/")
	return sessionID
}

// lookAtQuota warns of quota windows nearly used up, in front or not: a
// tree of agents can use one up before anyone looks.
func (a *alerter) lookAtQuota() {
	if a.quotas == nil {
		return
	}
	found := a.quotaWatcher.Look(a.quotas())
	if len(found) == 0 || !a.settings().Notify.Quota {
		return
	}
	for _, q := range found {
		a.show(quotaNotice(q, time.Now()))
	}
}

func quotaNotice(q alerts.QuotaAlert, now time.Time) notice {
	name := "Codex"
	switch q.Provider {
	case agent.Claude:
		name = "Claude"
	case agent.Antigravity:
		name = "Antigravity"
	}
	n := notice{ID: q.ID, Title: locales.NotifyQuota(name, quotaWindowName(q.Window), strconv.Itoa(int(q.Window.UsedPercent)))}
	if !q.Window.ResetsAt.IsZero() && q.Window.ResetsAt.After(now) {
		n.Body = locales.NotifyQuotaResets(friendlyDuration(q.Window.ResetsAt.Sub(now)))
	}
	return n
}

// friendlyDuration says how long, as the quota panel does.
func friendlyDuration(d time.Duration) string {
	mins := int(math.Ceil(d.Minutes()))
	switch {
	case mins >= 24*60:
		return locales.DurationDaysHours(mins/(24*60), mins%(24*60)/60)
	case mins >= 60:
		return locales.DurationHoursMinutes(mins/60, mins%60)
	default:
		return locales.DurationMinutes(mins)
	}
}

// quotaWindowName names a window, as the quota panel does.
func quotaWindowName(w quota.Window) string {
	name := locales.QuotaOther()
	switch w.Kind {
	case quota.FiveHour:
		name = locales.QuotaFiveHour()
	case quota.Weekly:
		name = locales.QuotaWeekly()
	}
	if w.Label != "" {
		name += " · " + w.Label
	}
	return name
}
