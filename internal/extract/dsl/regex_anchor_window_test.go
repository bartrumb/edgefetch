package dsl

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestAnchorWindowPlanEligibility(t *testing.T) {
	cases := []struct {
		pattern string
		want    bool
	}{
		{`(?i)[{,\s]["']?reach["']?\s*:\s*["']?([0-9]{2,4}(?:\.[0-9]{1,2})?)["']?`, true},
		{`(?i)[{,\s]["']?chainstay(?:Length)?["']?\s*:\s*([0-9]+)`, true},
		{`price":\s*"([0-9.]+)"`, true},
		{`(?i)\breach\b([0-9]+)`, false}, // word boundary looks behind the slice point
		{`^reach([0-9]+)`, false},        // begin-text anchor
		{`(?m)^\s*reach:(\d+)`, false},   // begin-line anchor
		{`.*reach([0-9]+)`, false},       // unbounded prefix
		{`(?:foo|bar)?([0-9]+)`, false},  // no mandatory literal of length >= 3
		{`(?i)(__nuxt__)`, false},        // capture-wrapped single literal: not a concat
		{`[^x]{2}ré([0-9]+)`, false},     // non-ASCII literal
		{`[^x]{2}reach([0-9]+)`, true},
	}
	for _, c := range cases {
		if got := buildAnchorWindowPlan(c.pattern) != nil; got != c.want {
			t.Errorf("buildAnchorWindowPlan(%q) eligible=%v, want %v", c.pattern, got, c.want)
		}
	}
}

// TestAnchorWindowDifferential checks the windowed search returns exactly the submatches of a whole-corpus search.
func TestAnchorWindowDifferential(t *testing.T) {
	patterns := []string{
		`(?i)[{,\s]["']?reach["']?\s*:\s*["']?([0-9]{2,4}(?:\.[0-9]{1,2})?)["']?`,
		`(?i)[{,\s]["']?stack["']?\s*:\s*["']?([0-9]{2,4}(?:\.[0-9]{1,2})?)["']?`,
		`(?i)[{,\s]["']?seatTubeAngle["']?\s*:\s*["']?([0-9]{2,4}(?:\.[0-9]{1,2})?)["']?`,
		`[^x]{2}reach([0-9]+)`,
		`(?:ab|ü)?Reach=([0-9]+)`,
		`(?i).{0,3}kelvin([0-9]+)`,
		`(?s).{0,5}sku:([A-Z0-9-]+)`,
	}
	pieces := []string{"reach", "REACH", "Reach", "stack", "seatTubeAngle", "kelvin", "\u212aelvin", "sku:", "Reach=",
		"x", "xx", "{", ",", " ", "\"", "'", ":", "485", "12.5", "ü", "é", "€", "\u017f", "\n", "abc", "SB140-X", "ab"}
	rng := rand.New(rand.NewSource(20261211))
	for trial := 0; trial < 3000; trial++ {
		var sb strings.Builder
		n := 4096 + rng.Intn(12000)
		for sb.Len() < n {
			if rng.Intn(4) == 0 {
				sb.WriteString(pieces[rng.Intn(len(pieces))])
			} else {
				sb.WriteByte(byte('a' + rng.Intn(26)))
			}
		}
		corpus := sb.String()
		if rng.Intn(3) == 0 { // cut at an arbitrary byte, possibly mid-rune
			corpus = corpus[:len(corpus)-rng.Intn(5)]
		}
		for _, pat := range patterns {
			re := regexp.MustCompile(pat)
			want := re.FindStringSubmatch(corpus)
			plan := getAnchorWindowPlan(pat)
			if plan == nil {
				t.Fatalf("pattern %q unexpectedly ineligible", pat)
			}
			var got []string
			if sub, found := plan.window(corpus); found {
				got = re.FindStringSubmatch(sub)
			}
			if strings.Join(want, "\x00") != strings.Join(got, "\x00") || (want == nil) != (got == nil) {
				t.Fatalf("trial %d pattern %q: whole-corpus %q != windowed %q", trial, pat, want, got)
			}
		}
	}
}

func TestAnchorWindowSpeedsUpLateMatch(t *testing.T) {
	pat := `(?i)[{,\s]["']?wheelbase["']?\s*:\s*["']?([0-9]{2,4}(?:\.[0-9]{1,2})?)["']?`
	corpus := strings.Repeat(`"padding_token_value",`, 30000) + `{"wheelbase":1242}`
	t0 := time.Now()
	got, ok := evalCachedLinearRegexSubmatch(pat, corpus, 1)
	if !ok || got != "1242" {
		t.Fatalf("got %q ok=%v", got, ok)
	}
	if el := time.Since(t0); el > 50*time.Millisecond {
		t.Fatalf("late anchored match took %v; the anchor window should skip the 600KB prefix", el)
	}
}
