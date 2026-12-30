package classify

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

func readBrowserCheckFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/browser_check_meb_verify.html")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const anubisBrowserCheckPage = `<!doctype html><html><head><title>Making sure you&#39;re not a bot!</title>
<link rel="stylesheet" href="/.within.website/x/xess/xess.min.css"><script id="anubis_version" type="application/json">"v1"</script>
<script id="anubis_challenge" type="application/json">{"rules":{"difficulty":4}}</script></head>
<body><h1>Making sure you're not a bot!</h1><p>Loading...</p>WORDS
<script src="/.within.website/x/cmd/anubis/static/js/main.mjs"></script></body></html>`

// Every classifier must agree on pages that pass their own browser check: the node uses ClassifyWAF, the hub
// ClassifyWAFAndChallengeFull, and the automatic-render gates ClassifyContentState.
func TestBrowserCheckPagesAreChallengesInEveryClassifier(t *testing.T) {
	anubisShort := strings.Replace(anubisBrowserCheckPage, "WORDS", "", 1)
	anubisLong := strings.Replace(anubisBrowserCheckPage, "WORDS", "<p>"+strings.Repeat("why am I seeing this ", 28)+"</p>", 1)
	for _, tc := range []struct{ name, page, vendor string }{
		{"meb_verify", readBrowserCheckFixture(t), "generic"},
		{"fastly", `<html><head><title>Checking</title></head><body><p>One moment.</p><script src="/_fs-ch-abc/script.js"></script></body></html>`, "fastly"},
		{"anubis", anubisShort, "generic"},
		{"anubis with its long explanation", anubisLong, "generic"},
		{"title only", `<html><head><title> Verifying Your Browser </title></head><body><script>run()</script></body></html>`, "generic"},
		{"radware", `<html><head><title>Radware Page</title><meta property="og:url" content="https://radware.com/" /></head><body><p>Loader page.</p></body></html>`, "generic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{"Content-Type": {"text/html; charset=utf-8"}}
			waf := ClassifyWAF(200, h, []byte(tc.page))
			if waf == nil || waf.Vendor != tc.vendor || waf.Category != "challenge" {
				t.Fatalf("ClassifyWAF = %+v", waf)
			}
			full := ClassifyWAFAndChallengeFull(WAFChallengeInput{Status: 200, RawHTML: tc.page})
			if full == nil || full.Vendor != tc.vendor || full.Category != "challenge" {
				t.Fatalf("ClassifyWAFAndChallengeFull = %+v", full)
			}
			if st := ClassifyContentState(200, tc.page, "", "https://site.example/", ""); tc.name != "title only" && tc.name != "anubis with its long explanation" && st.State != "temporarily_unavailable" {
				t.Fatalf("ClassifyContentState = %+v", st)
			}
			for _, kind := range []Kind{KindPage, KindScrape, KindRender} {
				if o, _ := Classify(kind, 200, h, []byte(tc.page)); o != OutcomeChallenge {
					t.Fatalf("Classify(%s) = %s, want challenge", kind, o)
				}
			}
		})
	}
}

func TestBrowserCheckMarkersInOrdinaryPagesAreNotChallenges(t *testing.T) {
	long := strings.Repeat("An ordinary sentence about how sites verify visitors. ", 40)
	for name, page := range map[string]string{
		"visible mention":    `<html><head><title>Notes</title><script src="/app.js"></script></head><body><p>The form posts to /__meb_verify and /_fs-ch- paths.</p></body></html>`,
		"code sample":        `<html><head><title>Notes</title><script src="/app.js"></script></head><body><pre>&lt;form action="/__meb_verify"&gt; fetch("/_fs-ch-x")</pre></body></html>`,
		"comment":            `<html><head><title>Notes</title><script src="/app.js"></script></head><body><!-- /__meb_verify --><p>Hello.</p></body></html>`,
		"json-ld":            `<html><head><title>Verifying your browser</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Article","headline":"Verifying your browser","articleBody":"How it works"}</script></head><body><script>x()</script></body></html>`,
		"long article":       `<html><head><title>Verifying your browser</title></head><body><article><p>` + long + `</p></article><script>post("/__meb_verify")</script></body></html>`,
		"thin client render": `<html><head><title>Dashboard</title></head><body><div id="root"></div><script src="/assets/app.js"></script></body></html>`,
	} {
		t.Run(name, func(t *testing.T) {
			if m := ClassifyWAF(200, nil, []byte(page)); m != nil {
				t.Fatalf("ClassifyWAF = %+v", m)
			}
			if m := ClassifyWAFAndChallengeFull(WAFChallengeInput{Status: 200, RawHTML: page}); m != nil {
				t.Fatalf("ClassifyWAFAndChallengeFull = %+v", m)
			}
		})
	}
}
