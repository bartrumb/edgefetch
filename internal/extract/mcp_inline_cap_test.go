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
