package extract

import "testing"

func TestClampMCPInlineChars(t *testing.T) {
	cases := []struct {
		name                      string
		requested, fallback, hard int
		allowLarge                bool
		wantChars                 int
		wantClamped               bool
	}{
		{"unset uses fallback below cap", 0, 32768, 262144, false, 32768, false},
		{"unset fallback above cap is clamped", 0, 100000, 500000, false, MCPSafeInlineChars, true},
		{"explicit small passes", 1000, 65536, 262144, false, 1000, false},
		{"explicit at cap passes", MCPSafeInlineChars, 65536, 262144, false, MCPSafeInlineChars, false},
		{"explicit large is clamped", 262144, 65536, 262144, false, MCPSafeInlineChars, true},
		{"allowLarge keeps explicit", 262144, 65536, 262144, true, 262144, false},
		{"allowLarge still bounded by hard max", 900000, 65536, 262144, true, 262144, false},
		{"allowLarge unset keeps fallback", 0, 100000, 500000, true, 100000, false},
		{"negative treated as unset", -5, 20000, 262144, false, 20000, false},
		{"hard max below cap", 5000, 3072, 4096, false, 4096, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, clamped := ClampMCPInlineChars(tc.requested, tc.fallback, tc.hard, tc.allowLarge)
			if got != tc.wantChars || clamped != tc.wantClamped {
				t.Fatalf("ClampMCPInlineChars(%d,%d,%d,%v) = (%d,%v), want (%d,%v)",
					tc.requested, tc.fallback, tc.hard, tc.allowLarge, got, clamped, tc.wantChars, tc.wantClamped)
			}
		})
	}
}

func TestCapInlineChunks(t *testing.T) {
	cases := []struct {
		name          string
		lengths       []int
		budget        int
		wantKeep      int
		wantTruncated bool
	}{
		{"no chunks", nil, 40000, 0, false},
		{"no budget keeps all", []int{50000, 50000}, 0, 2, false},
		{"negative budget keeps all", []int{50000}, -1, 1, false},
		{"all fit", []int{10000, 10000, 10000}, 40000, 3, false},
		{"exact fit", []int{20000, 20000}, 40000, 2, false},
		{"drops tail past budget", []int{15000, 15000, 15000, 15000, 5000}, 40000, 2, true},
		{"stops at first overflow, never skips ahead", []int{30000, 20000, 100}, 40000, 1, true},
		{"first chunk alone too big", []int{40001, 10}, 40000, 0, true},
		{"zero-length chunks are free", []int{0, 40000, 0}, 40000, 3, false},
		{"negative length treated as zero", []int{-5, 40000}, 40000, 2, false},
		{"65K of records under 40K cap", []int{6500, 6500, 6500, 6500, 6500, 6500, 6500, 6500, 6500, 6500}, MCPSafeInlineChars, 6, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keep, truncated := CapInlineChunks(tc.lengths, tc.budget)
			if keep != tc.wantKeep || truncated != tc.wantTruncated {
				t.Fatalf("CapInlineChunks(%v, %d) = (%d,%v), want (%d,%v)", tc.lengths, tc.budget, keep, truncated, tc.wantKeep, tc.wantTruncated)
			}
		})
	}
}
