package dsl

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestAnchorWindowPlanEligibility(t *testing.T) {
	const none, window, presence = 0, 1, 2 // no plan; search a part of the corpus; only rule the corpus out
	cases := []struct {
		pattern string
		want    int
	}{
		{`(?i)[{,\s]["']?reach["']?\s*:\s*["']?([0-9]{2,4}(?:\.[0-9]{1,2})?)["']?`, window},
		{`(?i)[{,\s]["']?chainstay(?:Length)?["']?\s*:\s*([0-9]+)`, window},
		{`price":\s*"([0-9.]+)"`, window},
		{`(?i)\breach\b([0-9]+)`, presence}, // word boundary looks behind the slice point
		{`^reach([0-9]+)`, presence},        // begin-text anchor
		{`(?m)^\s*reach:(\d+)`, presence},   // begin-line anchor
		{`.*reach([0-9]+)`, presence},       // unbounded prefix
		{`(?:foo|bar)?([0-9]+)`, none},      // no mandatory literal of length >= 3
		{`(?i)(__nuxt__)`, window},
		{`(?i)(instructure|class=["']ic-app|lor\.instructure\.com)`, window}, // one anchor per branch
		{`("selectedVertical"\s*:\s*"restaurant"|"Online Menu")`, window},
		{`(?i)(instructure|ab)`, none},           // a branch without a long enough literal
		{`(?i)(instructure|.*course)`, presence}, // a branch with an unbounded prefix
		{`[^x]{2}ré([0-9]+)`, none},              // non-ASCII literal
		{`[^x]{2}reach([0-9]+)`, window},
		{`<a\s[^<>]*href="https://status\.example/`, presence}, // `<a ` is on every page, the address is not
		{`<title>([^<]+) - Example Site`, window},
	}
	for _, c := range cases {
		got := none
		if plan := buildAnchorWindowPlan(c.pattern); plan != nil && plan.wholeCorpus {
			got = presence
		} else if plan != nil {
			got = window
		}
		if got != c.want {
			t.Errorf("buildAnchorWindowPlan(%q) = %d, want %d", c.pattern, got, c.want)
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
		`(?i)(reachstack|x["']?stack|kelvin[0-9:]|{[^a-z]{0,4}sku:)`,
		`(Reach=|"sku\s*:|abcd)(.)`,
		`(?i)[ux](seatTube|stacked|reach:)`,
		`(?i)\breach\b.?([0-9]*)`,
		`(?m)^[^\n]*sku:(.)`,
		`(?s)\{.*reach=([0-9]+)`,
		`(?i)rea[bc]h["':]([a-z0-9])`,
		`(?i)"(?:reach|stack)["']([a-z:]+)`,
		`(sku|abc)+:?(.)`,
		`x{1,2}(?:kel|ree)?(reach|abc)`,
		`<a\s[^<>]*Reach="([^"]*)`,
	}
	pieces := []string{"<a ", "Reach=\"", ">", "reach", "REACH", "Reach", "stack", "seatTubeAngle", "kelvin", "\u212aelvin", "sku:", "Reach=",
		"x", "xx", "{", ",", " ", "\"", "'", ":", "485", "12.5", "ü", "é", "€", "\u017f", "\n", "abc", "SB140-X", "ab"}
	rng := rand.New(rand.NewSource(20261211))
	for trial := 0; trial < 300; trial++ {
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
			re := regexp.MustCompile("(?i)" + pat)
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

// TestAnchorWindowSkipsPrefix asserts the work saved by size, not wall time, so it holds under -race and on slow runners.
func TestAnchorWindowSkipsPrefix(t *testing.T) {
	pat := `(?i)[{,\s]["']?wheelbase["']?\s*:\s*["']?([0-9]{2,4}(?:\.[0-9]{1,2})?)["']?`
	corpus := strings.Repeat(`"padding_token_value",`, 30000) + `{"wheelbase":1242}`
	sub, found := getAnchorWindowPlan(pat).window(corpus)
	if !found || len(sub) > 64 {
		t.Fatalf("window found=%v len=%d, want the short tail of a %d-byte corpus", found, len(sub), len(corpus))
	}
	if got, ok := evalCachedLinearRegexSubmatch(pat, corpus, 1); !ok || got != "1242" {
		t.Fatalf("got %q ok=%v", got, ok)
	}
}

// TestAnchorsAreTelling: a page that holds only the common part of a pattern is ruled out without running the regex.
func TestAnchorsAreTelling(t *testing.T) {
	page := strings.Repeat(`<div class="card"><a href="/p/1" class='x'>Wheel</a></div><title>T</title>`, 200)
	for _, pat := range []string{
		`(?i)(instructure-uploads|ic-app-main|class=["']ic-app|env\.course)`,
		`(?i)(<redoc[\s>]|__redoc_state__|class="redoc-wrap|class="swagger-ui)`,
		`(<a\s[^<>]*href="https://instatus\.com/|powered by <a href="https://cachethq\.io)`,
		`<div\b[^>]*\bid\s*=\s*['"]?divSMaint['"]?([^>]*)>`,
	} {
		plan := getAnchorWindowPlan(pat)
		if plan == nil {
			t.Errorf("%q has no plan", pat)
			continue
		}
		if _, found := plan.window(page); found {
			t.Errorf("%q: anchors %+v are on an ordinary page", pat, plan.anchors)
		}
	}
}

// TestShippedPatternsMatchLikeTheirRegex runs each adapter's regexExtract patterns on the adapter's own fixtures, with the
// literal shortcuts and without.
func TestShippedPatternsMatchLikeTheirRegex(t *testing.T) {
	raw, err := os.ReadFile("../manifests/compiled.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifests any
	if err := json.Unmarshal(raw, &manifests); err != nil {
		t.Fatal(err)
	}
	patterns := map[string]map[string]bool{} // adapter ID -> patterns
	var walk func(v any, id string)
	walk = func(v any, id string) {
		switch x := v.(type) {
		case map[string]any:
			if rx, ok := x["regexExtract"].(map[string]any); ok && id != "" {
				if p, ok := rx["pattern"].(string); ok {
					if patterns[id] == nil {
						patterns[id] = map[string]bool{}
					}
					patterns[id][p] = true
				}
			}
			if id == "" {
				id, _ = x["id"].(string)
			}
			for _, c := range x {
				walk(c, id)
			}
		case []any:
			for _, c := range x {
				walk(c, id)
			}
		}
	}
	walk(manifests, "")
	checked, matched := 0, 0
	files, _ := filepath.Glob("../adapters/*/*/fixtures/*.json")
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			MockPayload string `json:"mockPayload"`
		}
		if json.Unmarshal(data, &fx) != nil || fx.MockPayload == "" {
			continue
		}
		body := fx.MockPayload + strings.Repeat(" ", anchorWindowMinCorpus) // the shortcuts skip short texts
		for p := range patterns[filepath.Base(filepath.Dir(filepath.Dir(f)))] {
			re := getCachedLinearRegex(p)
			if re == nil || re.NumSubexp() < 1 {
				continue
			}
			want := ""
			if m := re.FindStringSubmatch(body); m != nil {
				want = m[1]
				matched++
			}
			checked++
			if got, _ := evalCachedLinearRegexSubmatch(p, body, 1); got != want {
				t.Errorf("%s: pattern %q: got %.80q, the regex gives %.80q", f, p, got, want)
			}
		}
	}
	if checked < 500 || matched < 200 {
		t.Fatalf("checked %d patterns, %d matched: the manifests or fixtures were not found", checked, matched)
	}
}
