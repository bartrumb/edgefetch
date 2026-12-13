package extract

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func TestDSLJSLiteralToJSON(t *testing.T) {
	for in, want := range map[string]string{
		`{"a":1} tail`: `{"a":1}`,
		`{a: 'x', /* c */ "b": [1,2,], }; window.y = {}`: `{"a":"x","b":[1,2]}`,
		`{a: 'it\'s </script> {', b: true}`:              `{"a":"it's </script> {","b":true}`,
		`{a: 1`:                                          "", `[1]`: `[1]`, ``: "", `{a b}`: "",
	} {
		got, ok := dslJSLiteralToJSONGo(in)
		if ok != (want != "") {
			t.Errorf("%q: ok = %v (%q)", in, ok, got)
			continue
		}
		var g, w any
		if want != "" && (json.Unmarshal([]byte(got), &g) != nil || json.Unmarshal([]byte(want), &w) != nil || b49JSON(g) != b49JSON(w)) {
			t.Errorf("%q = %s, want %s", in, got, want)
		}
	}
	start := time.Now()
	for _, unit := range []string{"{", "{a:", "{a:'", "/*", "[", `"`} {
		dslJSLiteralToJSONGo("{a:" + strings.Repeat(unit, 1_500_000/len(unit)))
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("unbalanced literals took %v", d)
	}
}

func b49JSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// TestDSLJSLiteralCostIsLinear feeds balanced literals whose every part makes the scanners read ahead to the end.
func TestDSLJSLiteralCostIsLinear(t *testing.T) {
	const size = 1_500_000
	start := time.Now()
	for _, unit := range []string{"=/[", "(/[", "a:/[,", "a:(/[ ,", "return/[", "a(,", "[,", "*a(,", "get a(,", "a:`\\u{`,", "...a,"} {
		dslJSLiteralToJSONGo("{" + strings.Repeat(unit, size/len(unit)) + "}")
		normalizeJSObjectLiteralToJSONM4("{a:" + strings.Repeat(unit, size/len(unit)) + "}")
	}
	if d := time.Since(start); d > 20*time.Second { // 2.5 s with -race, minutes if quadratic; listed in ci.yml CPU_BUDGET_TESTS
		t.Errorf("hostile literals took %v", d)
	}
	if _, ok := dslJSLiteralToJSONGo("{a:" + strings.Repeat("`${", 1000) + "1" + strings.Repeat("}`", 1000) + "}"); ok {
		t.Error("a template literal nested 1,000 deep was accepted")
	}
	if got, ok := dslJSLiteralToJSONGo("{a: `x${`y${1}`}`, b: /[/]/g, c: 2}"); !ok || !strings.Contains(got, `"c":`) {
		t.Errorf("ordinary nesting = %q, %v", got, ok)
	}
}

// FuzzDSLJSLiteralToJSON: what the hook accepts is always valid JSON of bounded size.
func FuzzDSLJSLiteralToJSON(f *testing.F) {
	f.Add(`{a: 'x', "b": [1,2,],}`)
	f.Add(`{a: /re{/g, b: ` + "`t${1}`" + `}`)
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 64*1024 {
			return
		}
		got, ok := dslJSLiteralToJSONGo(src)
		if ok && (!json.Valid([]byte(got)) || len(got) > 8*len(src)+64) {
			t.Fatalf("accepted %q as %.200q (%d bytes)", src, got, len(got))
		}
	})
}

// TestDSLV2Batch49LongNextDataBoard: the Go said "of 100" for every longer board.
func TestDSLV2Batch49LongNextDataBoard(t *testing.T) {
	row := `{"title":"Crew Member","location":"Austin, TX","url":"/jobs/1"}`
	page := `<html><head><title>Jobs | Example</title></head><body>olivia paradox.ai<script id="__NEXT_DATA__" type="application/json">{"props":{"jobs":[` +
		strings.Repeat(row+",", 129) + row + `]}}</script></body></html>`
	got := runExternalHTMLModeForTest("paradox_olivia_html", page, "https://jobs.mchire.com/jobs")
	old := b49Legacy("paradox_olivia_html", page, "https://jobs.mchire.com/jobs")
	if got == nil || old == nil || got.Total == nil || old.Total == nil {
		t.Fatalf("got %v, legacy %v", got, old)
	}
	if *got.Total != 130 || *old.Total == 130 || len(got.Records) != len(old.Records) {
		t.Errorf("total %d (legacy %d), records %d (legacy %d)", *got.Total, *old.Total, len(got.Records), len(old.Records))
	}
}

// FuzzDSLTextLinesIsSafe runs `plainField` `mode: textLines` with the production sanitizers: no raw "<" may come out.
func FuzzDSLTextLinesIsSafe(f *testing.F) {
	f.Add("&ltscript")
	f.Add("<p>a</p>&amp;lt;script&amp;gt;x<li><b>b")
	f.Add("[x](javascript:alert(1))<p>")
	spec := dsl.Spec{
		Source: dsl.SourceSpec{Kind: "json"},
		Vars:   map[string]dsl.VarSpec{"t": {Paths: []string{"t"}, Steps: []dsl.StepSpec{{Op: "plainField", Mode: "textLines", MaxChars: 5000}}}},
		Emit:   dsl.EmitSpec{TitleTemplate: "T", BodyVar: "t"},
	}
	opts := dsl.ExecuteOptions{Sanitizer: &dsl.SanitizerHooks{
		SanitizeMeta: SanitizeScrapedMeta, IsSafePublicHTTPSURL: isSafePublicHTTPSFeedURL,
		SanitizeUntrustedMarkdown: SanitizeScrapedMarkdown, SanitizePlainField: dslPlainFieldHookGo,
	}}
	f.Fuzz(func(t *testing.T, src string) {
		body, err := json.Marshal(map[string]string{"t": src})
		if err != nil || len(src) > 32*1024 {
			return
		}
		doc, ok := dsl.Execute(spec, dsl.Input{Body: string(body), URL: "https://example.com/"}, opts)
		if !ok {
			return
		}
		if strings.ContainsRune(doc.Markdown, '<') || strings.Contains(strings.ToLower(doc.Markdown), "](javascript:") {
			t.Fatalf("%q gives unsafe Markdown %q", src, doc.Markdown)
		}
	})
}
