package classify

import (
	"strings"
	"testing"
)

// A /robots.txt that answers HTTP 429 must not be reported as "timed out or returned 5xx".
func TestRobotsUnreachableSuggestionNamesRateLimit(t *testing.T) {
	const u = "https://shop.example.com/products/widget"
	cases := []struct {
		name, problem, want, notWant string
	}{
		{"429", "robots_unreachable: /robots.txt returned HTTP 429 (disallow assumed per RFC 9309)", "rate-limited (429)", "timed out or returned 5xx"},
		{"unexpected 429", "robots_unreachable: /robots.txt returned unexpected HTTP 429", "rate-limited (429)", "timed out"},
		{"503", "robots_unreachable: /robots.txt returned HTTP 503 (disallow assumed per RFC 9309)", "timed out or returned 5xx", "429"},
		{"timeout", "robots_unreachable: timed out fetching /robots.txt (disallow assumed per RFC 9309): context deadline exceeded", "timed out or returned 5xx", "429"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := RefineBlockedInfoMap(RefineBlockedMapInput{URL: u, Outcome: "robots_unreachable", Problem: tc.problem, NowMs: 1})
			sug, _ := m["suggestion"].(string)
			if m["reason"] != "robots_unreachable" || !strings.Contains(sug, tc.want) || strings.Contains(sug, tc.notWant) {
				t.Fatalf("RefineBlockedInfoMap = %#v, want suggestion containing %q and not %q", m, tc.want, tc.notWant)
			}
			if !strings.HasPrefix(sug, "shop.example.com's /robots.txt ") {
				t.Fatalf("suggestion must name the host: %q", sug)
			}
		})
	}
}
