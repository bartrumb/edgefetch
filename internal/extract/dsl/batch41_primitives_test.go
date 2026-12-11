package dsl

import (
	"regexp"
	"strings"
	"testing"
	"unicode"
)

func TestBatch41HTMLTableAllTablesAndSlidingPairs(t *testing.T) {
	htmlBody := `<!doctype html><html><body>
		<table class="banner"><tr><td>Navigation</td></tr></table>
		<table class="summary">
			<tr><td>&nbsp;</td><th>Legal Name:</th><td>ACME LOGISTICS LLC</td><td></td><th>USDOT Number:</th><td>1234567</td></tr>
		</table>
		<table class="details">
			<tr><th>Operating Authority Status:</th><td>AUTHORIZED FOR Property</td><th>Power Units:</th><td>42</td></tr>
		</table>
	</body></html>`

	spec := Spec{
		DSL: 2,
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				Tables: map[string]HTMLTableSpec{
					"firstOnly": {CSS: "table", Mode: "kv", NormalizeKeys: true},
					"multiKV":   {CSS: "table", Mode: "kv", AllTables: true, SlidingPairs: true, NormalizeKeys: true},
				},
			},
		},
		Vars: map[string]VarSpec{
			"firstLegal": {Paths: []string{"firstOnly.legal name"}},
			"legal":      {Paths: []string{"multiKV.legal name"}},
			"dot":        {Paths: []string{"multiKV.usdot number"}},
			"auth":       {Paths: []string{"multiKV.operating authority status"}},
			"units":      {Paths: []string{"multiKV.power units"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{legal} ({dot})",
			Bullets: []BulletSpec{
				{Label: "Authority", Template: "{auth}", WhenVar: "auth"},
				{Label: "Units", Template: "{units}", WhenVar: "units"},
				{Label: "FirstOnly", Template: "{firstLegal}", WhenVar: "firstLegal"},
			},
		},
	}

	doc, ok := Execute(spec, Input{Body: htmlBody, URL: "https://safer.fmcsa.dot.gov/query.asp"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed")
	}
	if doc.Title != "ACME LOGISTICS LLC (1234567)" {
		t.Fatalf("unexpected title %q", doc.Title)
	}
	if !strings.Contains(doc.Markdown, "- **Authority**: AUTHORIZED FOR Property") ||
		!strings.Contains(doc.Markdown, "- **Units**: 42") ||
		strings.Contains(doc.Markdown, "FirstOnly") {
		t.Fatalf("unexpected markdown:\n%s", doc.Markdown)
	}
}

func FuzzBatch41HTMLTableAllTablesAndSlidingPairs(f *testing.F) {
	f.Add(`<table><tr><td></td><th>Key A:</th><td>Val 1</td></tr></table><table><tr><th>Key B:</th><td>Val 2</td></tr></table>`)
	f.Add(`<table><tr><td><table><tr><th>Nested:</th><td>Inner</td></tr></table></td></tr></table>`)
	f.Add(`<table><tr><td>A</td><td>B</td><td>C</td><td>D</td><td>E</td></tr></table>`)

	spec := Spec{
		DSL: 2,
		Source: SourceSpec{
			Kind: "html",
			HTML: &HTMLSourceSpec{
				Tables: map[string]HTMLTableSpec{
					"kv":   {CSS: "table", Mode: "kv", AllTables: true, SlidingPairs: true, NormalizeKeys: true, MaxRows: 30, MaxCols: 8},
					"rows": {CSS: "table", Mode: "rows", AllTables: true, MaxRows: 30, MaxCols: 8},
				},
			},
		},
		Vars: map[string]VarSpec{
			"t": {Literal: "OK"},
			"a": {Paths: []string{"kv.key a"}},
			"n": {LenOf: "rows"},
		},
		Emit: EmitSpec{
			TitleTemplate: "{t} {a} {n}",
		},
	}

	f.Fuzz(func(t *testing.T, rawHTML string) {
		if len(rawHTML) > 65536 {
			return
		}
		d1, ok1 := Execute(spec, Input{Body: rawHTML, URL: "https://example.com/p"}, ExecuteOptions{})
		d2, ok2 := Execute(spec, Input{Body: rawHTML, URL: "https://example.com/p"}, ExecuteOptions{})
		if ok1 != ok2 {
			t.Fatalf("non-deterministic ok: %v vs %v", ok1, ok2)
		}
		if ok1 && (d1.Title != d2.Title || d1.Markdown != d2.Markdown) {
			t.Fatalf("non-deterministic output: %q vs %q", d1.Markdown, d2.Markdown)
		}
	})
}

func TestFastLiteralRegexExtractSimpleFoldCompleteness(t *testing.T) {
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		f := unicode.SimpleFold(r)
		for f != r && f != 0 {
			if f < 0x80 {
				if r != '\u017f' && r != '\u212a' {
					t.Fatalf("unexpected non-ASCII rune U+%04X folding to ASCII U+%04X", r, f)
				}
			}
			f = unicode.SimpleFold(f)
		}
	}
}

var fastLiteralRegexParityPatterns = []string{
	`(<)`,
	`(>)`,
	`(foo|foobar)`,
	`(foobar|foo)`,
	`(brightspotcdn\.|brightspot\.cached|bspcontentuuid|bsp-|richtextarticlebody|richtextstorybody|page-headline)`,
	`(?i)(application/ld\+json|serialized-server-data)`,
	`(newspack-|newspack_|wpcomvip|automattic\.com/vip|wp-vip)`,
	`(medium\.com|"medium"|'medium'|medium://)`,
	`(<h1|<article|<table|application/ld\+json|application/ld&#43;json|application/ld&#x2b;json|__next_data__|__nuxt)`,
	`(?s)^(.*?)</head>`,
	`(?is)^(.*?)</script>`,
	`(?i)(id="root"|id="app"|id="__next"|enable javascript)`,
}

func TestFastLiteralRegexExtractMatchesRE2(t *testing.T) {
	corpora := []string{
		"",
		"</head>",
		"<html><head>\n<title>Test</title>\n</HEAD><body><h1>Hi</h1></body></html>",
		"prefix FOOBAR suffix",
		"later foobar and earlier bsp-widget",
		"unicode long-s \u017ferialized-server-data and kelvin wpcomvip-\u212ait",
		"escaped application/ld+json and automattic.com/vip",
		`<meta property="og:site_name" content='Medium'>`,
		strings.Repeat("<noscript>", 1000) + strings.Repeat("<script>", 1000),
	}
	for _, pat := range fastLiteralRegexParityPatterns {
		plan := getFastLiteralRegexPlan(pat)
		if plan == nil || !plan.eligible {
			t.Fatalf("expected pattern %q to be fast-path eligible", pat)
		}
		re := regexp.MustCompile("(?i)" + pat)
		for _, c := range corpora {
			got, okGot := evalCachedLinearRegexSubmatch(pat, c, 1)
			m := re.FindStringSubmatch(c)
			want := ""
			okWant := false
			if len(m) > 1 && m[1] != "" {
				want = m[1]
				okWant = true
			}
			if okGot != okWant || got != want {
				t.Fatalf("pattern %q on %q: got (%q, %v), want (%q, %v)", pat, c, got, okGot, want, okWant)
			}
		}
	}
}

func FuzzFastLiteralRegexExtractMatchesRE2(f *testing.F) {
	f.Add("<html><head><title>X</title></head><body><h1>Hello</h1></body></html>", uint8(0))
	f.Add("FOOBAR foo \u017f \u212a application/ld+json", uint8(3))
	f.Add("</head><head></HEAD>", uint8(9))

	compiled := make([]*regexp.Regexp, len(fastLiteralRegexParityPatterns))
	for i, p := range fastLiteralRegexParityPatterns {
		compiled[i] = regexp.MustCompile("(?i)" + p)
	}

	f.Fuzz(func(t *testing.T, corpus string, idx uint8) {
		if len(corpus) > 32768 {
			return
		}
		pIdx := int(idx) % len(fastLiteralRegexParityPatterns)
		pat := fastLiteralRegexParityPatterns[pIdx]
		got, okGot := evalCachedLinearRegexSubmatch(pat, corpus, 1)
		m := compiled[pIdx].FindStringSubmatch(corpus)
		want := ""
		okWant := false
		if len(m) > 1 && m[1] != "" {
			want = m[1]
			okWant = true
		}
		if okGot != okWant || got != want {
			t.Fatalf("pattern %q mismatch: got (%q, %v), want (%q, %v)", pat, got, okGot, want, okWant)
		}
	})
}
