package dsl

import (
	"strings"
	"testing"
)

func TestBatch40WAFProbe(t *testing.T) {
	if CheckWAFProbe("") {
		t.Fatal("empty probe must not trigger")
	}
	if CheckWAFProbe("<html><head><title>valid government record</title></head><body>ok</body></html>") {
		t.Fatal("clean probe must not trigger")
	}
	for _, sample := range []string{
		"<html><head><title>attention required! | cloudflare</title></head></html>",
		"<div class=\"cf-turnstile\"></div>",
		"<div>incapsula incident id: 12345</div>",
		"<h1>server error in '/' application</h1>",
	} {
		if !CheckWAFProbe(strings.ToLower(sample)) {
			t.Fatalf("expected CheckWAFProbe true for %q", sample)
		}
	}
	smallCP := `<script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script>`
	largeCP := smallCP + strings.Repeat("a", 16384)
	if !CheckWAFProbeOpts(smallCP, true) {
		t.Fatal("small challenge-platform page must still trigger when gateChallengePlatform is true")
	}
	if !CheckWAFProbe(largeCP) {
		t.Fatal("default CheckWAFProbe must reject challenge-platform even on >= 16 KiB pages")
	}
	if CheckWAFProbeOpts(largeCP, true) {
		t.Fatal("gateChallengePlatform must exempt passive challenge-platform embeds on >= 16 KiB pages")
	}
}

func TestBatch40RejectNegativeTitle(t *testing.T) {
	st := StepSpec{Op: "rejectNegativeTitle", Values: []string{"search", "uspto"}}
	for _, neg := range []string{
		"404 Not Found",
		"Just a moment... | Example",
		"Scheduled Maintenance",
		"500 Internal Server Error",
		"Brand | Error",
		"Good Title\nPage Not Found - Portal",
		"Search",
		"USPTO!",
	} {
		if got := EvalRejectNegativeTitle(neg, st); got != "" {
			t.Fatalf("expected %q to reject to empty, got %q", neg, got)
		}
	}
	for _, pos := range []string{
		"Gross Domestic Product (GDP)",
		"USPTO Trademark SN 88123456\nTrademark Status & Document Retrieval",
		"Search Results for Electric Bikes",
	} {
		if got := EvalRejectNegativeTitle(pos, st); got != pos {
			t.Fatalf("expected %q preserved, got %q", pos, got)
		}
	}
}

func TestBatch40CleanCompositeTitle(t *testing.T) {
	st := StepSpec{Op: "cleanCompositeTitle", Values: []string{"careers", "job details"}, MaxChars: 120}
	cases := []struct {
		in   string
		want string
	}{
		{"Home", ""},
		{"Careers!", ""},
		{"Gross Domestic Product | FRED | Home", "Gross Domestic Product — FRED"},
		{"Senior Engineer - Careers - Acme Corp", "Senior Engineer — Acme Corp"},
		{"Welcome : Loading...", ""},
		{"Plain Stand-Alone Title", "Plain Stand-Alone Title"},
	}
	for _, tc := range cases {
		if got := EvalCleanCompositeTitle(tc.in, st, nil); got != tc.want {
			t.Fatalf("EvalCleanCompositeTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBatch40SelectAllExcludeCSSAndWildcardJSONLdAndDottedHumanDate(t *testing.T) {
	rawHTML := `<!doctype html><html><head>
<script type="application/ld+json">{"@context":"https://schema.org","name":"Any Node","datePublished":"Sep. 14, 2010"}</script>
</head><body>
<div id="switch-prod-list"><p>Explore Our Apps chrome paragraph one.</p><p>Mobile chrome paragraph two.</p></div>
<main><p>Real economic series note paragraph one.</p><p>Real economic series note paragraph two.</p></main>
<div class="copyright-note"><p>Hidden copyright chrome paragraph.</p></div>
</body></html>`

	spec := Spec{
		DSL: Version2,
		Guard: &GuardSpec{
			RejectWAFProbe: true,
		},
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				JSONLd: map[string]HTMLJSONLdSpec{
					"anyLd": {Types: []string{"*"}, MaxNodes: 5},
				},
				SelectAll: map[string]HTMLSelectAllSpec{
					"notes": {
						CSS:        "main p, p",
						MaxItems:   2,
						ExcludeCSS: []string{"#switch-prod-list", ".copyright-note"},
						Fields: map[string]HTMLFieldReadSpec{
							"text": {CSSText: []string{":scope"}},
						},
					},
				},
			},
		},
		Vars: map[string]VarSpec{
			"title": {Paths: []string{"anyLd.0.name"}},
			"pub": {
				Paths: []string{"anyLd.0.datePublished"},
				Steps: []StepSpec{{Op: "formatDate", Date: &DateFormatSpec{Layouts: []string{"humanDate"}, Output: "isoDate"}}},
			},
		},
		Emit: EmitSpec{
			TitleTemplate:    "{title}",
			PublishedTimeVar: "pub",
			Sections: []SectionSpec{
				{
					Heading:           "Notes",
					ArrayPath:         "notes",
					ItemVars:          map[string]VarSpec{"t": {Paths: []string{"text"}}},
					ItemBlockTemplate: "{t}",
				},
			},
		},
	}

	doc, ok := Execute(spec, Input{Body: rawHTML, URL: "https://fred.stlouisfed.org/series/GDP"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("expected Execute ok")
	}
	if doc.Title != "Any Node" || doc.PublishedTime != "2010-09-14" {
		t.Fatalf("unexpected title/pub: title=%q pub=%q", doc.Title, doc.PublishedTime)
	}
	if strings.Contains(doc.Markdown, "chrome") || !strings.Contains(doc.Markdown, "Real economic series note paragraph two.") {
		t.Fatalf("excludeCss failed to skip chrome before MaxItems=2:\n%s", doc.Markdown)
	}
}

func FuzzBatch40TitleStepsAndExcludeCSS(f *testing.F) {
	f.Add("GDP | FRED | Home", "search", "<div><nav><p>skip</p></nav><main><p>keep</p></main></div>")
	f.Add("404 Not Found\nPortal", "portal", "<p>hello</p>")
	f.Add("", "", "")
	f.Fuzz(func(t *testing.T, title, tok, htmlBody string) {
		var vals []string
		if strings.TrimSpace(tok) != "" && len(tok) <= MaxTitleStepValueBytes {
			vals = []string{tok}
		}
		negSt := StepSpec{Op: "rejectNegativeTitle", Values: vals}
		r1 := EvalRejectNegativeTitle(title, negSt)
		r2 := EvalRejectNegativeTitle(title, negSt)
		if r1 != r2 {
			t.Fatalf("non-deterministic EvalRejectNegativeTitle: %q vs %q", r1, r2)
		}
		if r1 != "" && EvalRejectNegativeTitle(r1, negSt) != r1 {
			t.Fatalf("EvalRejectNegativeTitle not idempotent on surviving title %q", r1)
		}

		compSt := StepSpec{Op: "cleanCompositeTitle", Values: vals, MaxChars: 256}
		c1 := EvalCleanCompositeTitle(title, compSt, nil)
		c2 := EvalCleanCompositeTitle(title, compSt, nil)
		if c1 != c2 {
			t.Fatalf("non-deterministic EvalCleanCompositeTitle: %q vs %q", c1, c2)
		}
		if len(c1) > MaxScalarOutputBytes {
			t.Fatalf("output exceeds MaxScalarOutputBytes: %d", len(c1))
		}

		if len(htmlBody) <= 32768 {
			doc := parseHTMLDoc(htmlBody, MaxHTMLBytes)
			rows := evalHTMLSelectAll(doc, HTMLSelectAllSpec{
				CSS:        "p, span, a",
				MaxItems:   10,
				ExcludeCSS: []string{"nav", "footer"},
				Fields:     map[string]HTMLFieldReadSpec{"t": {CSSText: []string{":scope"}}},
			}, &htmlReadContext{rawHTML: htmlBody})
			if len(rows) > 10 {
				t.Fatalf("selectAll exceeded MaxItems=10: %d", len(rows))
			}
		}
	})
}

func TestCheckWAFProbeIgnoresIncidentalWordingOnContentPages(t *testing.T) {
	filler := strings.Repeat("<p>statutory text of the section</p>", 600) // > 16 KiB
	for _, needle := range []string{"site under maintenance", "scheduled maintenance", "temporarily unavailable"} {
		if CheckWAFProbe("<title>17 u.s.c. 107</title><div>some features are " + needle + ".</div>" + filler) {
			t.Errorf("%q in a banner must not reject a content page", needle)
		}
		if !CheckWAFProbe("<title>" + needle + "</title>" + filler) {
			t.Errorf("%q in the title must reject a page of any size", needle)
		}
		if !CheckWAFProbe("<title>agency</title><p>" + needle + "</p>") {
			t.Errorf("%q must still reject a small page", needle)
		}
	}
	script := `<script src="/_incapsula_resource?swjiylwa=1"></script>`
	if CheckWAFProbe("<title>record</title>" + script + filler) {
		t.Error("the embedded Imperva script must not reject a content page")
	}
	if !CheckWAFProbe("<title></title>" + script) {
		t.Error("the Imperva script must still reject a small page")
	}
	if !CheckWAFProbe("<title>x</title>cf_chl_opt" + filler) {
		t.Error("a hard challenge marker must reject a page of any size")
	}
}
