package main

import (
	"context"
	"strings"

	"agent-desk/internal/agent"
	"agent-desk/internal/alerts"
	"agent-desk/internal/config"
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
	settings func() config.Settings
	// active reports whether agent-desk is the app in front.
	active func() bool
	// show shows a notification without waiting for it.
	show  func(notice)
	badge func(int)

	wake      chan struct{}
	watcher   alerts.Watcher
	lastBadge int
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
