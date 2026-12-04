package quota

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// agyBucket is one bucket of a fake `agy usage --json` answer.
type agyBucket struct {
	window    string // "5h" or "weekly"
	remaining float64
	disabled  bool
}

// agyGroup is one group of a fake answer: its name and buckets.
type agyGroup struct {
	name    string
	buckets []agyBucket
}

// agyJSON renders a successful `agy usage --json` answer. Every bucket
// resets well after agyNow, so none expires during a test.
func agyJSON(groups ...agyGroup) []byte {
	var gs []string
	for _, g := range groups {
		var bs []string
		for _, b := range g.buckets {
			name, reset := "Five Hour Limit Remaining", "2026-12-04T13:00:00Z"
			if b.window == "weekly" {
				name, reset = "Weekly Limit Remaining", "2026-12-09T06:00:00Z"
			}
			bs = append(bs, fmt.Sprintf(`{"id":%q,"name":%q,"window":%q,"disabled":%t,"remaining_fraction":%g,"reset_time":%q}`,
				g.name+"-"+b.window, name, b.window, b.disabled, b.remaining, reset))
		}
		gs = append(gs, fmt.Sprintf(`{"name":%q,"buckets":[%s]}`, g.name, strings.Join(bs, ",")))
	}
	return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[` + strings.Join(gs, ",") + `]}}}`)
}

var agyNow = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// scriptedAgy is an AntigravityCLI whose Runner answers each read with the
// next of answers; an error answer stands for a failed run. No real CLI runs.
func scriptedAgy(t *testing.T, answers ...any) (AntigravityCLI, *int) {
	t.Helper()
	calls := 0
	return AntigravityCLI{
		Path: "/fake/agy",
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			// This runs on the service's refresh goroutine: report with
			// Errorf, never Fatalf.
			if name != "/fake/agy" || strings.Join(args, " ") != "usage --json" {
				t.Errorf("unexpected command: %s %v", name, args)
				return nil, errors.New("unexpected command")
			}
			if calls >= len(answers) {
				t.Errorf("read %d has no scripted answer", calls+1)
				return nil, errors.New("no scripted answer")
			}
			a := answers[calls]
			calls++
			switch a := a.(type) {
			case []byte:
				return a, nil
			case error:
				return nil, a
			}
			t.Errorf("bad scripted answer %T", a)
			return nil, errors.New("bad scripted answer")
		},
	}, &calls
}

// refreshAgy refreshes svc and returns its Antigravity snapshot.
func refreshAgy(t *testing.T, svc *Service) Snapshot {
	t.Helper()
	svc.Refresh(context.Background())
	snaps := svc.Snapshots()
	return snaps[len(snaps)-1]
}

func findWindow(ws []Window, kind WindowKind, label string) (Window, bool) {
	for _, w := range ws {
		if w.Kind == kind && w.Label == label {
			return w, true
		}
	}
	return Window{}, false
}

// headroom is the tightest remaining share of the primary windows, as the
// hand-off dialog counts it (view.providerHeadroom).
func headroom(s Snapshot) float64 {
	lowest := 100.0
	for _, w := range s.PrimaryWindows() {
		if rem := 100 - w.UsedPercent; rem < lowest {
			lowest = rem
		}
	}
	return lowest
}

var bothOn = agyJSON(
	agyGroup{"Gemini Models", []agyBucket{{"5h", 0.9, false}, {"weekly", 0, false}}},
	agyGroup{"Claude and GPT models", []agyBucket{{"5h", 0.8, false}, {"weekly", 0.5, false}}},
)

// The reported case: a full week is shown, then the next normal read keeps
// the five-hour windows on and marks every weekly window disabled. The old
// weekly use must go, and the remaining share comes from the windows on.
func TestAntigravityDisabledWeeklyReplacesTheOldReading(t *testing.T) {
	weeklyOff := agyJSON(
		agyGroup{"Gemini Models", []agyBucket{{"5h", 0.7, false}, {"weekly", 1, true}}},
		agyGroup{"Claude and GPT models", []agyBucket{{"5h", 0.6, false}, {"weekly", 1, true}}},
	)
	src, _ := scriptedAgy(t, bothOn, weeklyOff)
	svc := NewService(Options{Antigravity: src, Now: func() time.Time { return agyNow }})

	first := refreshAgy(t, svc)
	if w, ok := findWindow(first.Windows, Weekly, "Gemini"); !ok || w.UsedPercent != 100 {
		t.Fatalf("first read: Gemini weekly = %+v, %v; want 100%% used", w, ok)
	}
	if got := headroom(first); got != 0 {
		t.Fatalf("first read: headroom = %v, want 0 (week used up)", got)
	}

	second := refreshAgy(t, svc)
	if !second.Available || second.Failed {
		t.Fatalf("second read: available=%v failed=%v", second.Available, second.Failed)
	}
	for _, w := range second.Windows {
		if w.Kind == Weekly {
			t.Fatalf("disabled weekly window still shown: %+v (all %+v)", w, second.Windows)
		}
	}
	if len(second.Windows) != 2 {
		t.Fatalf("second read windows = %+v, want the two five-hour windows", second.Windows)
	}
	if w, ok := findWindow(second.Windows, FiveHour, "Gemini"); !ok || w.UsedPercent != 30 {
		t.Fatalf("Gemini five-hour = %+v, %v; want 30%% used", w, ok)
	}
	if w, ok := findWindow(second.Windows, FiveHour, "Claude / GPT"); !ok || w.UsedPercent != 40 {
		t.Fatalf("Claude / GPT five-hour = %+v, %v; want 40%% used", w, ok)
	}
	if got := headroom(second); got != 70 {
		t.Fatalf("headroom = %v, want 70 from the Gemini five-hour window", got)
	}
}

// A read that merely leaves the weekly buckets out (data incomplete) keeps
// the last unexpired weekly reading, as before.
func TestAntigravityOmittedWeeklyKeepsTheLastReading(t *testing.T) {
	weeklyMissing := agyJSON(
		agyGroup{"Gemini Models", []agyBucket{{"5h", 0.7, false}}},
		agyGroup{"Claude and GPT models", []agyBucket{{"5h", 0.6, false}}},
	)
	src, _ := scriptedAgy(t, bothOn, weeklyMissing)
	svc := NewService(Options{Antigravity: src, Now: func() time.Time { return agyNow }})
	refreshAgy(t, svc)
	got := refreshAgy(t, svc)
	if w, ok := findWindow(got.Windows, Weekly, "Gemini"); !ok || w.UsedPercent != 100 {
		t.Fatalf("omitted Gemini weekly = %+v, %v; want the last reading kept", w, ok)
	}
	if w, ok := findWindow(got.Windows, Weekly, "Claude / GPT"); !ok || w.UsedPercent != 50 {
		t.Fatalf("omitted Claude / GPT weekly = %+v, %v; want the last reading kept", w, ok)
	}
	if w, ok := findWindow(got.Windows, FiveHour, "Gemini"); !ok || w.UsedPercent != 30 {
		t.Fatalf("Gemini five-hour = %+v, %v; want the new reading", w, ok)
	}
}

// With several groups, each bucket follows its own report: one group's
// weekly window disabled goes, another's merely left out stays.
func TestAntigravityDisabledAndOmittedBucketsInDifferentGroups(t *testing.T) {
	mixed := agyJSON(
		agyGroup{"Gemini Models", []agyBucket{{"5h", 0.7, false}, {"weekly", 1, true}}},
		agyGroup{"Claude and GPT models", []agyBucket{{"5h", 0.6, false}}},
	)
	src, _ := scriptedAgy(t, bothOn, mixed)
	svc := NewService(Options{Antigravity: src, Now: func() time.Time { return agyNow }})
	refreshAgy(t, svc)
	got := refreshAgy(t, svc)
	if w, ok := findWindow(got.Windows, Weekly, "Gemini"); ok {
		t.Fatalf("disabled Gemini weekly kept: %+v", w)
	}
	if w, ok := findWindow(got.Windows, Weekly, "Claude / GPT"); !ok || w.UsedPercent != 50 {
		t.Fatalf("omitted Claude / GPT weekly = %+v, %v; want the last reading kept", w, ok)
	}
	if hr := headroom(got); hr != 70 {
		t.Fatalf("Gemini-first headroom = %v, want 70", hr)
	}
}

// Every bucket switched off is a successful answer with nothing to show,
// not a failed read that would keep the old windows.
func TestAntigravityAllBucketsDisabled(t *testing.T) {
	allOff := agyJSON(
		agyGroup{"Gemini Models", []agyBucket{{"5h", 1, true}, {"weekly", 1, true}}},
		agyGroup{"Claude and GPT models", []agyBucket{{"5h", 1, true}, {"weekly", 1, true}}},
	)
	src, _ := scriptedAgy(t, bothOn, allOff)
	svc := NewService(Options{Antigravity: src, Now: func() time.Time { return agyNow }})
	refreshAgy(t, svc)
	got := refreshAgy(t, svc)
	if !got.Available || got.Failed || len(got.Windows) != 0 {
		t.Fatalf("all disabled: available=%v failed=%v windows=%+v; want available, no windows", got.Available, got.Failed, got.Windows)
	}
}

// A window switched off and later on again shows the new reading, never the
// one from before it was switched off.
func TestAntigravityWeeklyReenabledShowsTheNewReading(t *testing.T) {
	weeklyOff := agyJSON(
		agyGroup{"Gemini Models", []agyBucket{{"5h", 0.7, false}, {"weekly", 1, true}}},
		agyGroup{"Claude and GPT models", []agyBucket{{"5h", 0.6, false}, {"weekly", 1, true}}},
	)
	weeklyMissing := agyJSON(
		agyGroup{"Gemini Models", []agyBucket{{"5h", 0.7, false}}},
		agyGroup{"Claude and GPT models", []agyBucket{{"5h", 0.6, false}}},
	)
	backOn := agyJSON(
		agyGroup{"Gemini Models", []agyBucket{{"5h", 0.7, false}, {"weekly", 0.75, false}}},
		agyGroup{"Claude and GPT models", []agyBucket{{"5h", 0.6, false}, {"weekly", 0.9, false}}},
	)
	src, _ := scriptedAgy(t, bothOn, weeklyOff, weeklyMissing, backOn)
	svc := NewService(Options{Antigravity: src, Now: func() time.Time { return agyNow }})
	refreshAgy(t, svc)
	refreshAgy(t, svc)
	// A later gap after the switch-off does not bring the old week back.
	gap := refreshAgy(t, svc)
	if w, ok := findWindow(gap.Windows, Weekly, "Gemini"); ok {
		t.Fatalf("weekly reading from before the switch-off came back: %+v", w)
	}
	got := refreshAgy(t, svc)
	if w, ok := findWindow(got.Windows, Weekly, "Gemini"); !ok || w.UsedPercent != 25 {
		t.Fatalf("re-enabled Gemini weekly = %+v, %v; want 25%% used", w, ok)
	}
	if w, ok := findWindow(got.Windows, Weekly, "Claude / GPT"); !ok || w.UsedPercent != 10 {
		t.Fatalf("re-enabled Claude / GPT weekly = %+v, %v; want 10%% used", w, ok)
	}
}

// A failed read still keeps the last data and marks it old, and an answer
// with no buckets at all is still an error.
func TestAntigravityFailuresKeepTheLastData(t *testing.T) {
	empty := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`)
	src, calls := scriptedAgy(t, bothOn, errors.New("agy exited 1"), empty, []byte(`{"status":"ERROR"}`))
	svc := NewService(Options{Antigravity: src, Now: func() time.Time { return agyNow }})
	want := refreshAgy(t, svc).Windows
	for i := 0; i < 3; i++ {
		got := refreshAgy(t, svc)
		if !got.Failed || len(got.Windows) != len(want) {
			t.Fatalf("read %d: failed=%v windows=%+v; want the last %d windows kept", *calls, got.Failed, got.Windows, len(want))
		}
	}
	if _, err := (AntigravityCLI{Run: func(context.Context, string, ...string) ([]byte, error) { return empty, nil }}).Fetch(context.Background()); err == nil {
		t.Fatal("an answer with no buckets is not an error")
	}
}

// The parser tells a bucket switched off from one left out, per kind and
// group; a key that also has a bucket on is not off.
func TestParseAntigravityKeepsDisabledBuckets(t *testing.T) {
	raw := agyJSON(
		agyGroup{"Gemini Models", []agyBucket{{"5h", 0.5, false}, {"weekly", 1, true}, {"weekly", 0.4, false}}},
		agyGroup{"Claude and GPT models", []agyBucket{{"weekly", 1, true}}},
	)
	snap, err := parseAntigravityCLIUsage(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []windowKey{{Weekly, "Claude / GPT"}}
	if len(snap.disabled) != 1 || snap.disabled[0] != want[0] {
		t.Fatalf("disabled = %+v, want %+v", snap.disabled, want)
	}
	if w, ok := findWindow(snap.Windows, Weekly, "Gemini"); !ok || w.UsedPercent != 60 {
		t.Fatalf("Gemini weekly on = %+v, %v", w, ok)
	}
	if c := (Snapshot{disabled: want}).clone(); &c.disabled[0] == &want[0] {
		t.Fatal("clone shares the disabled list")
	}
}

// A read that has both kinds of window, but leaves out one group's weekly
// bucket, keeps that bucket's last unexpired reading: another group having
// returned its weekly window says nothing about this one. Compare the same
// read with that bucket explicitly disabled, which drops it.
func TestAntigravityOneGroupOmitsItsWeekly(t *testing.T) {
	for _, tc := range []struct {
		name         string
		geminiWeekly []agyBucket
		keptWeekly   bool
		headroom     float64
	}{
		{name: "omitted", geminiWeekly: nil, keptWeekly: true, headroom: 0},
		{name: "disabled", geminiWeekly: []agyBucket{{"weekly", 1, true}}, keptWeekly: false, headroom: 70},
	} {
		t.Run(tc.name, func(t *testing.T) {
			second := agyJSON(
				agyGroup{"Gemini Models", append([]agyBucket{{"5h", 0.7, false}}, tc.geminiWeekly...)},
				agyGroup{"Claude and GPT models", []agyBucket{{"5h", 0.6, false}, {"weekly", 0.5, false}}},
			)
			src, _ := scriptedAgy(t, bothOn, second)
			svc := NewService(Options{Antigravity: src, Now: func() time.Time { return agyNow }})
			refreshAgy(t, svc)
			got := refreshAgy(t, svc)
			if !got.Available || got.Failed {
				t.Fatalf("available=%v failed=%v", got.Available, got.Failed)
			}
			w, ok := findWindow(got.Windows, Weekly, "Gemini")
			if ok != tc.keptWeekly || (ok && w.UsedPercent != 100) {
				t.Fatalf("Gemini weekly = %+v, %v; want kept=%v at 100%% used (all %+v)", w, ok, tc.keptWeekly, got.Windows)
			}
			if w, ok := findWindow(got.Windows, FiveHour, "Gemini"); !ok || w.UsedPercent != 30 {
				t.Fatalf("Gemini five-hour = %+v, %v; want the new 30%%", w, ok)
			}
			if w, ok := findWindow(got.Windows, FiveHour, "Claude / GPT"); !ok || w.UsedPercent != 40 {
				t.Fatalf("Claude / GPT five-hour = %+v, %v; want the new 40%%", w, ok)
			}
			if w, ok := findWindow(got.Windows, Weekly, "Claude / GPT"); !ok || w.UsedPercent != 50 {
				t.Fatalf("Claude / GPT weekly = %+v, %v; want 50%%", w, ok)
			}
			want := 3
			if tc.keptWeekly {
				want = 4
			}
			if len(got.Windows) != want {
				t.Fatalf("windows = %+v, want %d", got.Windows, want)
			}
			if hr := headroom(got); hr != tc.headroom {
				t.Fatalf("Gemini headroom = %v, want %v", hr, tc.headroom)
			}
		})
	}
}

// A bucket left out after its week has reset is not kept: its old use is no
// longer true.
func TestAntigravityOmittedWeeklyPastItsResetIsDropped(t *testing.T) {
	second := agyJSON(
		agyGroup{"Gemini Models", []agyBucket{{"5h", 0.7, false}}},
		agyGroup{"Claude and GPT models", []agyBucket{{"5h", 0.6, false}, {"weekly", 0.5, false}}},
	)
	src, _ := scriptedAgy(t, bothOn, second)
	now := agyNow
	svc := NewService(Options{Antigravity: src, Now: func() time.Time { return now }})
	refreshAgy(t, svc)
	now = time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC) // past every reset in bothOn
	got := refreshAgy(t, svc)
	if w, ok := findWindow(got.Windows, Weekly, "Gemini"); ok {
		t.Fatalf("Gemini weekly past its reset kept: %+v", w)
	}
	if len(got.Windows) != 3 || headroom(got) != 70 {
		t.Fatalf("windows = %+v, headroom %v; want the three read, 70 left", got.Windows, headroom(got))
	}
}
