package agent

import "testing"

func TestEstimateCostAndCacheHitPercent(t *testing.T) {
	u := Usage{Input: 100_000, Cached: 80_000, Output: 10_000}
	cost := EstimateCostUSD(Claude, "claude-sonnet-4-6", u)
	// uncached 20k * $3/M = $0.06, cached 80k * $0.3/M = $0.024, output 10k * $15/M = $0.15 => $0.234
	if cost < 0.23 || cost > 0.24 {
		t.Fatalf("cost = %f, want ~0.234", cost)
	}
	if got := FormatCostUSD(cost); got != "~$0.23" {
		t.Fatalf("FormatCostUSD = %q", got)
	}
	if got := FormatCostUSD(0.001); got != "<$0.01" {
		t.Fatalf("small cost = %q", got)
	}
	pct, ok := CacheHitPercent(u)
	if !ok || pct != 80 {
		t.Fatalf("CacheHitPercent = %d, %v", pct, ok)
	}
	if _, ok := CacheHitPercent(Usage{Input: 100}); ok {
		t.Fatal("expected no cache hit pct when Cached == 0")
	}
}
