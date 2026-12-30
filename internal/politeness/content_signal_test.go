package politeness

import "testing"

func TestHasContentSignalDisallowed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		val  string
		want bool
	}{
		{"empty", "", false},
		{"simple disallow", "ai-input=no", true},
		{"with search yes", "search=yes, ai-input=no, ai-train=no", true},
		{"semicolon and quoted uppercase", `search=yes; ai-input = "NO"`, true},
		{"single quoted", "ai-input='no'", true},
		{"explicit allow", "search=yes, ai-input=yes, ai-train=no", false},
		{"override no then yes", "ai-input=no, ai-input=yes", false},
		{"override yes then no", "ai-input=yes, ai-input=no", true},
		{"substring prefix trap", "not-ai-input=no", false},
		{"substring value trap", "ai-input=no-wait", false},
		{"unrelated directive", "ai-train=no, search=yes", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasContentSignalDisallowed(tc.val); got != tc.want {
				t.Fatalf("HasContentSignalDisallowed(%q) = %v, want %v", tc.val, got, tc.want)
			}
		})
	}
}
