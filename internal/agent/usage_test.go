package agent

import (
	"testing"
	"time"
)

func TestUsageKeepsTokensPerDay(t *testing.T) {
	u := Usage{Input: 9000, Output: 10}
	u = u.WithDaily("2026-11-28", 9000)
	u = u.WithDaily("2026-12-01", 4)
	u = u.WithDaily("2026-12-01", 6)
	got := u.DailyTokens()
	if len(got) != 2 || got["2026-11-28"] != 9000 || got["2026-12-01"] != 10 {
		t.Fatalf("daily = %v (raw %q)", got, u.Daily)
	}
	if (Usage{}).WithDaily("2026-12-01", 0).Daily != "" {
		t.Fatal("nothing used still recorded a day")
	}
	if len((Usage{Daily: "garbage;2026-12-01=x"}).DailyTokens()) != 0 {
		t.Fatal("a broken entry was read")
	}
}

func TestUsageKeepsOnlyTheLatestDays(t *testing.T) {
	var u Usage
	for d := 1; d <= dailyKeep+10; d++ {
		u = u.WithDaily(dayKey(2025, 1, d), 1)
	}
	got := u.DailyTokens()
	if len(got) != dailyKeep {
		t.Fatalf("kept %d days, want %d", len(got), dailyKeep)
	}
	if _, ok := got[dayKey(2025, 1, 1)]; ok {
		t.Fatal("the oldest day was kept")
	}
	if _, ok := got[dayKey(2025, 1, dailyKeep+10)]; !ok {
		t.Fatal("the newest day was dropped")
	}
}

func dayKey(y, mo, d int) string {
	return time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC).Format(DayLayout)
}
