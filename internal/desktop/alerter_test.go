package desktop

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/config"
	"agent-desk/internal/quota"
	"agent-desk/locales"
)

type alertRig struct {
	mu       sync.Mutex
	sessions []agent.Snapshot
	settings config.Settings
	active   bool
	shown    []notice
	badges   []int
}

func newAlertRig() (*alertRig, *alerter) {
	r := &alertRig{settings: config.Defaults()}
	a := newAlerter(
		func() []agent.Snapshot { r.mu.Lock(); defer r.mu.Unlock(); return r.sessions },
		func() config.Settings { r.mu.Lock(); defer r.mu.Unlock(); return r.settings },
	)
	a.active = func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.active }
	a.show = func(n notice) { r.mu.Lock(); defer r.mu.Unlock(); r.shown = append(r.shown, n) }
	a.badge = func(n int) { r.mu.Lock(); defer r.mu.Unlock(); r.badges = append(r.badges, n) }
	return r, a
}

func (r *alertRig) set(s ...agent.Snapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions = s
}

func waiting(id, title string, approvals ...string) agent.Snapshot {
	s := agent.Snapshot{ID: id, Title: title, Status: agent.StatusWaiting}
	for _, a := range approvals {
		s.Approvals = append(s.Approvals, agent.Approval{ID: a, Title: "go test " + a})
	}
	return s
}

func TestAlerterNotifiesInTheBackgroundOnly(t *testing.T) {
	r, a := newAlertRig()
	a.look() // remembers the start
	r.set(waiting("s1", "Fix the build", "a1"))
	r.active = true
	a.look()
	if len(r.shown) != 0 || len(r.badges) != 2 || r.badges[1] != 1 {
		t.Fatalf("in front: shown %+v, badges %v", r.shown, r.badges)
	}
	r.active = false
	r.set(waiting("s1", "Fix the build", "a1", "a2"))
	a.look()
	want := notice{ID: "s1/a2", Title: locales.NotifyApproval("Fix the build"), Body: "go test a2"}
	if len(r.shown) != 1 || r.shown[0] != want || r.badges[len(r.badges)-1] != 2 {
		t.Fatalf("shown %+v, badges %v", r.shown, r.badges)
	}
}

func TestAlerterFollowsTheSettings(t *testing.T) {
	r, a := newAlertRig()
	working := agent.Snapshot{ID: "s1", Status: agent.StatusWorking}
	r.set(working)
	a.look()
	r.settings.Notify = config.Notify{Approvals: true, Finished: false}
	r.set(agent.Snapshot{ID: "s1", Status: agent.StatusDone}, waiting("s2", "", "x"))
	a.look()
	if len(r.shown) != 1 || r.shown[0].Title != locales.NotifyApproval(locales.SessionUntitled()) {
		t.Fatalf("shown = %+v", r.shown)
	}
	r.settings.Notify = config.Notify{Finished: true}
	r.set(working, agent.Snapshot{ID: "s3", Status: agent.StatusWorking})
	a.look()
	r.set(agent.Snapshot{ID: "s1", Title: "A", Status: agent.StatusDone}, agent.Snapshot{ID: "s3", Title: "B", Status: agent.StatusFailed}, waiting("s4", "", "y"))
	a.look()
	if len(r.shown) != 3 || r.shown[1].Title != locales.NotifyFinished("A") || r.shown[2].Title != locales.NotifyFailed("B") {
		t.Fatalf("shown = %+v", r.shown)
	}
}

func TestAlerterRunsUntilStopped(t *testing.T) {
	r, a := newAlertRig()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.run(ctx); close(done) }()
	r.set(waiting("s1", "T", "a1"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		a.poke()
		a.poke() // pokes close together never block
		r.mu.Lock()
		n := len(r.badges)
		last := 0
		if n > 0 {
			last = r.badges[n-1]
		}
		r.mu.Unlock()
		if last == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the badge never counted the waiting action")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestNoticeSessionReadsTheID(t *testing.T) {
	for id, want := range map[string]string{"s1/a2": "s1", "s1/done": "s1", "plain": "plain"} {
		if got := noticeSession(id); got != want {
			t.Errorf("noticeSession(%q) = %q", id, got)
		}
	}
	if !strings.Contains(locales.NotifyFinished("X"), "X") {
		t.Fatal("the title names the session")
	}
}

func TestAQuotaNearlyUsedUpWarnsEvenInFront(t *testing.T) {
	r, a := newAlertRig()
	var snaps []quota.Snapshot
	a.quotas = func() []quota.Snapshot { return snaps }
	resets := time.Now().Add(26 * time.Hour)
	snaps = []quota.Snapshot{
		{Provider: agent.Codex, Available: true, Windows: []quota.Window{{Kind: quota.Weekly, UsedPercent: 70, ResetsAt: resets}}},
		{Provider: agent.Claude, Available: true}, // read, so its next window is news
	}
	a.look()
	r.active = true
	snaps = []quota.Snapshot{{Provider: agent.Codex, Available: true, Windows: []quota.Window{{Kind: quota.Weekly, UsedPercent: 93, ResetsAt: resets}}}}
	a.look()
	if len(r.shown) != 1 || r.shown[0].Title != locales.NotifyQuota("Codex", locales.QuotaWeekly(), "93") || !strings.Contains(r.shown[0].Body, "1") {
		t.Fatalf("shown = %+v", r.shown)
	}
	r.settings.Notify.Quota = false
	snaps = []quota.Snapshot{{Provider: agent.Claude, Available: true, Windows: []quota.Window{{Kind: quota.FiveHour, UsedPercent: 95, Label: "Opus"}}}}
	a.look()
	if len(r.shown) != 1 {
		t.Fatalf("warned with the warning off: %+v", r.shown)
	}
	if quotaWindowName(quota.Window{Kind: quota.FiveHour, Label: "Opus"}) != locales.QuotaFiveHour()+" · Opus" {
		t.Fatal("a labelled window is misnamed")
	}
}
