package passages

import (
	"math"
	"testing"
)

func TestClampSearchLimitAndFTSMatchQuery(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	if got := ClampSearchLimit(nil); got != 10 {
		t.Fatalf("nil limit: got %d, want 10", got)
	}
	if got := ClampSearchLimit(f(math.NaN())); got != 10 {
		t.Fatalf("NaN limit: got %d, want 10", got)
	}
	if got := ClampSearchLimit(f(-5)); got != 1 {
		t.Fatalf("negative limit: got %d, want 1", got)
	}
	if got := ClampSearchLimit(f(3e9)); got != 50 {
		t.Fatalf("overflow limit: got %d, want 50", got)
	}
	if got := ClampSearchLimit(f(12.9)); got != 12 {
		t.Fatalf("fractional limit: got %d, want 12", got)
	}

	if got := FTSMatchQuery(nil); got != "" {
		t.Fatalf("empty terms: got %q", got)
	}
	if got := FTSMatchQuery([]string{"alpha", "beta"}); got != `"alpha" OR "beta"` {
		t.Fatalf("match query: got %q", got)
	}
}
