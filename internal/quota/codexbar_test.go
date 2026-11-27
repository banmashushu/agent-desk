package quota

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func fakeRun(out []byte, err error, gotArgs *[]string) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		*gotArgs = append([]string{name}, args...)
		return out, err
	}
}

func TestCodexBarParsesClaudeWindows(t *testing.T) {
	raw, err := os.ReadFile("testdata/codexbar_claude.json")
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	src := CodexBar{Path: "/bin/codexbar", Run: fakeRun(raw, nil, &args)}

	snap, err := src.Fetch(ctxT(t))

	if err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{"/bin/codexbar", "usage", "--provider", "claude", "--source", "cli", "--format", "json"}
	if !slices.Equal(args, wantArgs) {
		t.Fatalf("args = %q", args)
	}
	if snap.Plan != "Team" || len(snap.Windows) != 3 {
		t.Fatalf("snapshot = %+v", snap)
	}
	five, week, extra := snap.Windows[0], snap.Windows[1], snap.Windows[2]
	if five.Kind != FiveHour || five.UsedPercent != 52 || !five.ResetsAt.Equal(time.Date(2026, 11, 27, 14, 30, 0, 0, time.UTC)) {
		t.Errorf("five-hour = %+v", five)
	}
	if week.Kind != Weekly || week.UsedPercent != 33 {
		t.Errorf("weekly = %+v", week)
	}
	if extra.Kind != Weekly || extra.Label != "Fable only" || extra.UsedPercent != 0 {
		t.Errorf("extra = %+v", extra)
	}
	if strings.Contains(strings.ToLower(snap.Plan), "example") {
		t.Error("kept the organization")
	}
}

func TestCodexBarSkipsMissingWindows(t *testing.T) {
	out := []byte(`[{"provider":"claude","usage":{"primary":null,"secondary":{"usedPercent":10,"windowMinutes":10080,"resetsAt":"2026-11-30T11:00:00Z"},"loginMethod":"Max"}}]`)
	var args []string
	snap, err := CodexBar{Path: "x", Run: fakeRun(out, nil, &args)}.Fetch(ctxT(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 1 || snap.Windows[0].Kind != Weekly {
		t.Fatalf("windows = %+v", snap.Windows)
	}
}

func TestCodexBarErrors(t *testing.T) {
	cases := map[string]struct {
		out []byte
		err error
	}{
		"run fails":       {nil, errors.New("exit 1")},
		"not json":        {[]byte("oops"), nil},
		"no entries":      {[]byte(`[]`), nil},
		"no claude entry": {[]byte(`[{"provider":"codex","usage":{}}]`), nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var args []string
			if _, err := (CodexBar{Path: "x", Run: fakeRun(tc.out, tc.err, &args)}).Fetch(ctxT(t)); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestFindCodexBar(t *testing.T) {
	dir := t.TempDir()
	if _, ok := FindCodexBar(dir + "/missing"); ok {
		t.Fatal("found a CLI that does not exist")
	}
	exe := dir + "/CodexBarCLI"
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, ok := FindCodexBar(exe); !ok || got != exe {
		t.Fatalf("got %q, %v", got, ok)
	}
}
