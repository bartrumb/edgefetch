package dsl

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// PRIMITIVES-RFC P25-P30 runtime behaviour. Compile-time rules are covered by the shared
// testdata/page_state_primitives_validation_cases.json table (Go and hub).

func TestReadJSObjectLocators(t *testing.T) {
	ddo := HTMLJSObjectSpec{Locate: []JSObjectLocator{{Anchor: "phApp.ddo", Assign: true}, {Anchor: `"ddo"`}}}
	cases := []struct {
		name, body string
		spec       HTMLJSObjectSpec
		want       string // JSON of the decoded object, or "" for nil
	}{
		{"assignment", `<script>phApp.ddo = {"a":1};</script>`, ddo, `{"a":1}`},
		{"assignment with colon and newlines", "x = {phApp.ddo\n:\n {\"a\":\"b\"}}", ddo, `{"a":"b"}`},
		{"second locator after a failed assignment", `phApp.ddo("x"); var s = {"ddo": {"k": true}}`, ddo, `{"k":true}`},
		{"only the first anchor occurrence is tried", `phApp.ddo; phApp.ddo = {"a":1}`, HTMLJSObjectSpec{Locate: []JSObjectLocator{{Anchor: "phApp.ddo", Assign: true}}}, ""},
		{"maxOccurrences skips non-object and empty initializer", `window.gon = window.gon || {}; window.gon.k = "x"; window.gon = {"a":1}`, HTMLJSObjectSpec{Locate: []JSObjectLocator{{Anchor: "window.gon", Assign: true, MaxOccurrences: 4}}}, `{"a":1}`},
		{"maxOccurrences keeps empty initializer when nothing non-empty follows", `window.gon.k = "x"; window.gon = {};`, HTMLJSObjectSpec{Locate: []JSObjectLocator{{Anchor: "window.gon", Assign: true, MaxOccurrences: 4}}}, `{}`},
		{"braces inside strings", `phApp.ddo = {"s":"}{}}","t":"\"}"}`, ddo, `{"s":"}{}}","t":"\"}"}`},
		{"script end inside a string", `<script>phApp.ddo = {"h":"</script><script>alert(1)</script>"}</script>`, ddo, `{"h":"\u003c/script\u003e\u003cscript\u003ealert(1)\u003c/script\u003e"}`},
		{"unclosed object", `phApp.ddo = {"a": {"b": 1}`, ddo, ""},
		{"unterminated string", `phApp.ddo = {"a": "}}}}`, ddo, ""},
		{"not JSON (single quotes)", `phApp.ddo = {'a': 1}`, ddo, ""},
		{"trailing garbage inside braces", `phApp.ddo = {"a":1} x {"b":2}`, ddo, `{"a":1}`},
		{"object beyond maxBytes", `phApp.ddo = {"a":"` + strings.Repeat("x", 64) + `"}`, HTMLJSObjectSpec{Locate: []JSObjectLocator{{Anchor: "phApp.ddo", Assign: true, MaxBytes: 32}}}, ""},
		{"too deep for maxDepth", `phApp.ddo = ` + strings.Repeat(`{"a":`, 10) + `1` + strings.Repeat(`}`, 10), HTMLJSObjectSpec{Locate: []JSObjectLocator{{Anchor: "phApp.ddo", Assign: true}}, MaxDepth: 4}, ""},
		{"no anchor", `<p>nothing</p>`, ddo, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := readJSObject(tc.body, tc.spec)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("want nil, got %v", got)
				}
				return
			}
			b, _ := json.Marshal(got)
			if string(b) != tc.want {
				t.Fatalf("got %s, want %s", b, tc.want)
			}
		})
	}
}

// 100k nested braces, an unclosed 512 KiB object and a long run of escapes each cost one linear scan.
func TestReadJSObjectAdversarialIsLinear(t *testing.T) {
	spec := HTMLJSObjectSpec{Locate: []JSObjectLocator{
		{Anchor: "state", Assign: true, MaxBytes: MaxJSObjectBytes},
		{Anchor: "state", MaxBytes: MaxJSObjectBytes},
	}, MaxDepth: MaxJSObjectDepth}
	bodies := map[string]string{
		"100k nesting":     "state = " + strings.Repeat("{", 100_000) + strings.Repeat("}", 100_000),
		"100k unclosed":    "state = " + strings.Repeat("{", 100_000),
		"escapes":          `state = {"a":"` + strings.Repeat(`\\`, 200_000) + `"}`,
		"many quotes":      "state = {" + strings.Repeat(`"",`, 150_000),
		"repeated anchors": strings.Repeat("state ", 200_000),
	}
	for name, body := range bodies {
		start := time.Now()
		got := readJSObject(body, spec)
		if name != "escapes" && got != nil {
			t.Fatalf("%s: want nil, got an object", name)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("%s: took %v", name, d)
		}
	}
}

func TestReadJSONLdNamed(t *testing.T) {
	body := `<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"WebPage"},{"@type":"JobPosting","title":"A"}]}</script>` +
		`<script type="application/ld+json">{"@type":"ItemList","itemListElement":[{"@type":"ListItem","item":{"@type":["jobposting"],"title":"B"}}]}</script>` +
		`<script type="application/ld+json">{"@type":"Organization","name":"Org"}</script>`
	got := readJSONLdNamed(body, HTMLJSONLdSpec{Types: []string{"JobPosting"}, ExpandItemLists: true})
	if len(got) != 2 {
		t.Fatalf("want 2 postings, got %d: %v", len(got), got)
	}
	if got[0].(map[string]any)["title"] != "A" || got[1].(map[string]any)["title"] != "B" {
		t.Fatalf("unexpected order: %v", got)
	}
	if n := readJSONLdNamed(body, HTMLJSONLdSpec{Types: []string{"JobPosting"}}); len(n) != 1 {
		t.Fatalf("without expandItemLists want 1 posting, got %d", len(n))
	}
	if n := readJSONLdNamed(body, HTMLJSONLdSpec{Types: []string{"jobposting"}, ScriptContains: "Organization"}); len(n) != 0 {
		t.Fatalf("scriptContains should keep only the Organization script, got %d postings", len(n))
	}
	if n := readJSONLdNamed(`<p>none</p>`, HTMLJSONLdSpec{Types: []string{"x"}}); n == nil || len(n) != 0 {
		t.Fatalf("want an empty non-nil slice, got %#v", n)
	}
	many := strings.Repeat(`<script type="application/ld+json">{"@type":"JobPosting","title":"x"}</script>`, 150)
	if n := readJSONLdNamed(many, HTMLJSONLdSpec{Types: []string{"jobposting"}, MaxNodes: 500}); len(n) > MaxJSONLdNodes {
		t.Fatalf("maxNodes cap not enforced: %d", len(n))
	}
}

func TestHTMLScriptStateThroughExecute(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "html", HTML: &HTMLSourceSpec{
			JSONLd:    map[string]HTMLJSONLdSpec{"postings": {Types: []string{"jobposting"}}},
			JSObjects: map[string]HTMLJSObjectSpec{"st": {Locate: []JSObjectLocator{{Anchor: "window.__STATE__", Assign: true}}}},
		}},
		Vars: map[string]VarSpec{
			"t": {Paths: []string{"postings.0.title"}},
			"n": {LenOf: "postings"},
			"s": {Paths: []string{"st.job.name"}},
		},
		Emit: EmitSpec{TitleTemplate: "{t} / {s} / {n}"},
	}
	body := `<html><head><script type="application/ld+json">{"@type":"JobPosting","title":"Clerk"}</script>` +
		`<script>window.__STATE__ = {"job":{"name":"Desk </script> work"}};</script></head><body></body></html>`
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc.Title != "Clerk / Desk &lt;/script> work / 1" {
		t.Fatalf("ok=%v title=%q", ok, doc.Title)
	}
}

func TestFallbackUnlessVars(t *testing.T) {
	fallback := Spec{Source: SourceSpec{Kind: "json"}, Vars: map[string]VarSpec{"b": {Paths: []string{"b"}}}, Emit: EmitSpec{TitleTemplate: "fallback {b}"}}
	spec := Spec{
		Guard:    &GuardSpec{RequireVars: []string{"gate"}, FallbackUnlessVars: []string{"a"}},
		Source:   SourceSpec{Kind: "json"},
		Vars:     map[string]VarSpec{"a": {Paths: []string{"a"}}, "gate": {Paths: []string{"gate"}}},
		Emit:     EmitSpec{TitleTemplate: "primary {a}"},
		Fallback: &fallback,
	}
	run := func(body string) string {
		doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok {
			return "<nil>"
		}
		return doc.Title
	}
	if got := run(`{"gate":"y","a":"x","b":"z"}`); got != "primary x" {
		t.Fatalf("got %q", got)
	}
	if got := run(`{"gate":"y","b":"z"}`); got != "fallback z" {
		t.Fatalf("blank fallbackUnlessVars var should run the fallback, got %q", got)
	}
	if got := run(`{"a":"x","b":"z"}`); got != "<nil>" {
		t.Fatalf("a failed requireVars must not reach the fallback, got %q", got)
	}
	noFallback := spec
	noFallback.Fallback = nil
	if doc, ok := Execute(noFallback, Input{Body: `{"gate":"y"}`, URL: "https://example.com/"}, ExecuteOptions{}); ok {
		t.Fatalf("no fallback: want nil, got %q", doc.Title)
	}
}

func TestEachVarsElementScope(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"locs": {
				Paths: []string{"locs"},
				Each:  &VarSpec{CoalesceVars: []string{"s", "addr"}},
				EachVars: map[string]VarSpec{
					"s":     {Paths: []string{EachScalarKey}, PathTypes: []string{"string"}},
					"city":  {Paths: []string{"address.city"}},
					"addr":  {Template: "{city} ({outer})", WhenVars: []string{"city"}},
					"loopA": {Template: "{loopB}"},
					"loopB": {Template: "{loopA}"},
				},
				Dedupe: &EachDedupe{},
				Join:   "; ",
			},
			"outer": {Literal: "O"},
			"cyc": {
				Paths:    []string{"locs"},
				Each:     &VarSpec{Template: "[{loopA}]"},
				EachVars: map[string]VarSpec{"loopA": {Template: "{loopB}"}, "loopB": {Template: "{loopA}"}},
				Join:     ",",
			},
		},
		Emit: EmitSpec{TitleTemplate: "{locs} | {cyc}"},
	}
	body := `{"locs":["Denver",{"address":{"city":"Austin"}},12345,{"address":{}},"Denver"]}`
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok {
		t.Fatal("no document")
	}
	if want := "Denver; Austin (O) | [],[],[],[],[]"; doc.Title != want {
		t.Fatalf("got %q, want %q", doc.Title, want)
	}
}

func TestPlainFieldStep(t *testing.T) {
	if got := evalPlainFieldStep("<b>A</b> &amp;   B\u200b", 10, nil); got != "A & B" {
		t.Fatalf("got %q", got)
	}
	if got := evalPlainFieldStep("abcdef", 3, nil); got != "abc" {
		t.Fatalf("got %q", got)
	}
	hooks := &SanitizerHooks{SanitizePlainField: func(s string, n int) string { return strings.ToUpper(s[:n]) }}
	if got := evalPlainFieldStep("abcdef", 2, hooks); got != "AB" {
		t.Fatalf("hook not used: %q", got)
	}
	if got := evalPlainFieldStep("   ", 5, hooks); got != "" {
		t.Fatalf("blank input should stay blank, got %q", got)
	}
}

func TestPathTypes(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"s":   {Paths: []string{"n", "s"}, PathTypes: []string{"string"}},
			"num": {Paths: []string{"s", "n"}, PathTypes: []string{"number"}},
			"obj": {LenOf: "o", PathTypes: []string{"object"}},
			"arr": {LenOf: "a", PathTypes: []string{"object"}},
		},
		Emit: EmitSpec{TitleTemplate: "{s}|{num}|{obj}|{arr}"},
	}
	doc, ok := Execute(spec, Input{Body: `{"n":12345,"s":"str","o":{"k":1,"j":2},"a":[1,2,3]}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc.Title != "str|12345|2|" {
		t.Fatalf("ok=%v title=%q", ok, doc.Title)
	}
}

func TestLimitAfterRequireItemBlock(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "json"},
		Emit: EmitSpec{
			TitleTemplate: "T",
			Sections: []SectionSpec{{
				ArrayPath: "rows", Limit: 2, LimitAfterRequire: true, RequireItemVar: "t",
				ItemVars:          map[string]VarSpec{"t": {Paths: []string{"t"}}, "blank": {Literal: " "}},
				ItemBlockTemplate: "{blank}",
				RecordFields:      map[string]string{"t": "{t}"},
			}},
		},
	}
	doc, ok := Execute(spec, Input{Body: `{"rows":[{"t":""},{"t":"a"},{"t":""},{"t":"b"},{"t":"c"}]}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok {
		t.Fatal("no document")
	}
	if len(doc.Records) != 2 || doc.Records[0]["t"] != "a" || doc.Records[1]["t"] != "b" {
		t.Fatalf("records %v", doc.Records)
	}
	if strings.Contains(doc.Markdown, "a") && strings.Contains(doc.Markdown, "b") && strings.Count(doc.Markdown, "\n") > 2 {
		t.Fatalf("records-only section rendered blocks: %q", doc.Markdown)
	}
}
