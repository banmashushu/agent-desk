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

// When a read returns both kinds of window but leaves out the Gemini weekly
// bucket, the hand-off headroom still counts the used-up Gemini week; when
// the same read marks that bucket disabled, the week no longer counts.
func TestHandoffHeadroomPerGroupWeekly(t *testing.T) {
	const first = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"id":"g-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9,"reset_time":"2026-12-04T13:00:00Z"},
			{"id":"g-wk","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-09T06:00:00Z"}
		]},
		{"name":"Claude and GPT models","buckets":[
			{"id":"c-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.8,"reset_time":"2026-12-04T13:00:00Z"},
			{"id":"c-wk","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.5,"reset_time":"2026-12-09T06:00:00Z"}
		]}
	]}}}`
	second := func(geminiWeekly string) string {
		return `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"id":"g-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.7,"reset_time":"2026-12-04T13:00:00Z"}` + geminiWeekly + `
		]},
		{"name":"Claude and GPT models","buckets":[
			{"id":"c-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.6,"reset_time":"2026-12-04T13:00:00Z"},
			{"id":"c-wk","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.5,"reset_time":"2026-12-09T06:00:00Z"}
		]}
	]}}}`
	}
	for _, tc := range []struct {
		name         string
		geminiWeekly string
		want         int
	}{
		{"omitted", "", 0},
		{"disabled", `,{"id":"g-wk","name":"Weekly Limit Remaining","window":"weekly","disabled":true,"remaining_fraction":1}`, 70},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answers := []string{first, second(tc.geminiWeekly)}
			read := 0
			src := quota.AntigravityCLI{Path: "/fake/agy", Run: func(context.Context, string, ...string) ([]byte, error) {
				if read >= len(answers) {
					t.Errorf("unscripted read %d", read+1)
					return nil, errors.New("unscripted read")
				}
				read++
				return []byte(answers[read-1]), nil
			}}
			now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
			svc := quota.NewService(quota.Options{Antigravity: src, Now: func() time.Time { return now }})
			svc.Refresh(context.Background())
			svc.Refresh(context.Background())
			core := newFakeCore()
			core.quotas = svc.Snapshots()
			m := NewModel(core)
			m.refreshQuotas()
			got, ok := m.providerHeadroom(agent.Antigravity)
			if !ok || got != tc.want {
				t.Fatalf("headroom = %d, %v; want %d (quota %+v)", got, ok, tc.want, core.quotas)
			}
		})
	}
}
