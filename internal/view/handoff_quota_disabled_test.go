package view

import (
	"context"
	"errors"
	"testing"
	"time"

	"agent-desk/internal/agent"
	"agent-desk/internal/quota"
)

// The hand-off headroom follows the Antigravity windows still on: after a
// read marks every weekly window disabled, a week used up before no longer
// counts as 0% left. The CLI is a scripted Runner; nothing real runs.
func TestHandoffHeadroomIgnoresDisabledAntigravityWeek(t *testing.T) {
	answers := [][]byte{
		[]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
			{"name":"Gemini Models","buckets":[
				{"id":"g-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9,"reset_time":"2026-12-04T13:00:00Z"},
				{"id":"g-wk","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-09T06:00:00Z"}
			]}
		]}}}`),
		[]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
			{"name":"Gemini Models","buckets":[
				{"id":"g-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.65,"reset_time":"2026-12-04T13:00:00Z"},
				{"id":"g-wk","name":"Weekly Limit Remaining","window":"weekly","disabled":true,"remaining_fraction":1}
			]}
		]}}}`),
	}
	read := 0
	src := quota.AntigravityCLI{Path: "/fake/agy", Run: func(context.Context, string, ...string) ([]byte, error) {
		if read >= len(answers) {
			t.Errorf("unscripted read %d", read+1)
			return nil, errors.New("unscripted read")
		}
		read++
		return answers[read-1], nil
	}}
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	svc := quota.NewService(quota.Options{Antigravity: src, Now: func() time.Time { return now }})

	headroomAfterRefresh := func() int {
		t.Helper()
		svc.Refresh(context.Background())
		core := newFakeCore()
		core.quotas = svc.Snapshots()
		m := NewModel(core)
		m.refreshQuotas()
		rem, ok := m.providerHeadroom(agent.Antigravity)
		if !ok {
			t.Fatalf("no Antigravity headroom from %+v", core.quotas)
		}
		return rem
	}
	if got := headroomAfterRefresh(); got != 0 {
		t.Fatalf("first read headroom = %d, want 0 (week used up)", got)
	}
	if got := headroomAfterRefresh(); got != 65 {
		t.Fatalf("headroom after the week was disabled = %d, want 65 from the five-hour window", got)
	}
}
