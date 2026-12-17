package dsl

import (
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// PRIMITIVES-RFC P31-P34 runtime behaviour. Compile-time rules are covered by the shared
// testdata/rich_text_split_primitives_validation_cases.json table (Go and hub).

// richTextTestConverter stands in for the host's no-images HTML-to-Markdown converter: it records the largest
// fragment it was given and returns the fragment with its tags marked, so the tests can see which branch ran.
type richTextTestConverter struct {
	calls   int
	maxSeen int
	out     func(string) string
}

func (c *richTextTestConverter) fn(html, _ string) (string, []string) {
	c.calls++
	if len(html) > c.maxSeen {
		c.maxSeen = len(html)
	}
	if c.out != nil {
		return c.out(html), nil
	}
	return "MD[" + html + "]", nil
}

func readSelectAllForTest(t *testing.T, body string, sa map[string]HTMLSelectAllSpec, conv HTMLToMarkdownFunc) map[string]any {
	t.Helper()
	res, ok := readHTMLSource(Input{Body: body, URL: "https://example.com/jobs/1"}, &HTMLSourceSpec{SelectAll: sa}, ExecuteOptions{HTMLToMarkdownNoImages: conv}, nil)
	if !ok || res == nil {
		t.Fatalf("readHTMLSource failed")
	}
	return res.rootObj
}

func selectAllField(root map[string]any, list string, i int, field string) (string, bool) {
	arr, _ := root[list].([]any)
	if i >= len(arr) {
		return "", false
	}
	m, _ := arr[i].(map[string]any)
	v, ok := m[field].(string)
	return v, ok
}

func TestCSSRichTextField(t *testing.T) {
	conv := &richTextTestConverter{}
	sa := map[string]HTMLSelectAllSpec{
		"arts": {CSS: "article", MaxItems: 4, Fields: map[string]HTMLFieldReadSpec{
			"b": {CSSRichText: &CSSRichTextSpec{MaxChars: 40}},
			"s": {CSSRichText: &CSSRichTextSpec{Selector: ".sum", MaxChars: 40}},
		}},
	}
	body := `<article><p>Hello <b>world</b></p><div class="sum">Lead &amp; <i>more</i></div></article>` +
		`<article>Plain &amp; simple   text</article>` +
		`<article>   </article>`
	root := readSelectAllForTest(t, body, sa, conv.fn)
	if got, _ := selectAllField(root, "arts", 0, "b"); !strings.HasPrefix(got, "MD[<p>Hello <b>world</b></p>") || utf16Len(got) > 40 {
		t.Fatalf("tag branch: %q", got)
	}
	if got, _ := selectAllField(root, "arts", 0, "s"); got != "MD[Lead &amp; <i>more</i>]" {
		t.Fatalf("selector branch: %q", got)
	}
	// No tag: the plain-field text (entities decoded, whitespace collapsed), and the converter is not called.
	before := conv.calls
	if got, _ := selectAllField(root, "arts", 1, "b"); got != evalPlainFieldStep(stripTagsInlineLinear("Plain &amp; simple   text"), 40, nil) || got == "" {
		t.Fatalf("plain branch: %q", got)
	}
	if conv.calls != before {
		t.Fatalf("converter called for the plain branch")
	}
	if got, _ := selectAllField(root, "arts", 2, "b"); got != "" {
		t.Fatalf("blank article: %q", got)
	}
}

func TestCSSRichTextBlankMarkdownFallsBackToPlainField(t *testing.T) {
	conv := &richTextTestConverter{out: func(string) string { return " \n " }}
	sa := map[string]HTMLSelectAllSpec{"a": {CSS: "main", MaxItems: 1, Fields: map[string]HTMLFieldReadSpec{"b": {CSSRichText: &CSSRichTextSpec{MaxChars: 100}}}}}
	root := readSelectAllForTest(t, `<main><span>Only &lt;text&gt;</span></main>`, sa, conv.fn)
	if got, _ := selectAllField(root, "a", 0, "b"); got != evalPlainFieldStep(stripTagsInlineLinear("<span>Only &lt;text&gt;</span>"), 100, nil) {
		t.Fatalf("got %q", got)
	}
}

func TestCSSRichTextUTF16Cut(t *testing.T) {
	conv := &richTextTestConverter{out: func(string) string { return "ab😀😀cd" }}
	sa := map[string]HTMLSelectAllSpec{"a": {CSS: "main", MaxItems: 1, Fields: map[string]HTMLFieldReadSpec{"b": {CSSRichText: &CSSRichTextSpec{MaxChars: 5}}}}}
	root := readSelectAllForTest(t, `<main><p>x</p></main>`, sa, conv.fn)
	// "ab" (2 units) + one astral rune (2 units) = 4; the next rune would make 6 > 5, so it is not split.
	if got, _ := selectAllField(root, "a", 0, "b"); got != "ab😀" {
		t.Fatalf("got %q", got)
	}
}

func TestCSSRichTextInputCapAndLinearTime(t *testing.T) {
	conv := &richTextTestConverter{out: func(h string) string { return "x" }}
	sa := map[string]HTMLSelectAllSpec{"a": {CSS: "article", MaxItems: MaxRichTextItems, Fields: map[string]HTMLFieldReadSpec{"b": {CSSRichText: &CSSRichTextSpec{MaxChars: MaxRichTextChars}}}}}
	big := "<article><p>" + strings.Repeat("é<b>z</b>", 200_000) + "</p></article>"
	body := strings.Repeat(big, 2) + strings.Repeat("<article><i>a</i></article>", 50)
	start := time.Now()
	root := readSelectAllForTest(t, body, sa, conv.fn)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	if conv.maxSeen > MaxRichTextInputBytes {
		t.Fatalf("converter saw %d bytes, cap %d", conv.maxSeen, MaxRichTextInputBytes)
	}
	if conv.calls > MaxRichTextItems {
		t.Fatalf("%d conversions, cap %d", conv.calls, MaxRichTextItems)
	}
	if arr, _ := root["a"].([]any); len(arr) > MaxRichTextItems {
		t.Fatalf("%d items", len(arr))
	}
}

func TestSelectAllKeepEmpty(t *testing.T) {
	body := `<main></main><main>x</main><main> </main>`
	fields := map[string]HTMLFieldReadSpec{"t": {CSSText: []string{":scope"}}}
	drop := readSelectAllForTest(t, body, map[string]HTMLSelectAllSpec{"m": {CSS: "main", MaxItems: 5, Fields: fields}}, nil)
	keep := readSelectAllForTest(t, body, map[string]HTMLSelectAllSpec{"m": {CSS: "main", MaxItems: 5, Fields: fields, KeepEmpty: true}}, nil)
	if n := len(drop["m"].([]any)); n != 1 {
		t.Fatalf("without keepEmpty: %d items", n)
	}
	got := keep["m"].([]any)
	if len(got) != 3 {
		t.Fatalf("with keepEmpty: %d items", len(got))
	}
	if v, _ := selectAllField(keep, "m", 0, "t"); v != "" {
		t.Fatalf("first kept item: %q", v)
	}
	if v, _ := selectAllField(keep, "m", 1, "t"); v != "x" {
		t.Fatalf("document order lost: %q", v)
	}
}

func regexSplitSpecForTest(tpl, pattern string, limit int, join string) Spec {
	return Spec{
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"src":   {Paths: []string{"s"}},
			"parts": {RegexSplit: &RegexSplitSpec{Template: tpl, Pattern: pattern, Limit: limit}, Each: &VarSpec{Paths: []string{"_value"}, Steps: []StepSpec{{Op: "trim"}}}, Join: join},
		},
		Emit: EmitSpec{TitleTemplate: "{parts}"},
	}
}

func TestRegexSplit(t *testing.T) {
	cases := []struct {
		name, src, pattern string
		limit              int
		join, want         string
	}{
		{"pipes and dashes", "A | B - C | D", `\s*\|\s*|\s+-\s+`, 6, "/", "A/B/C/D"},
		{"limit keeps the rest", "A | B - C | D", `\s*\|\s*|\s+-\s+`, 2, "/", "A/B - C | D"},
		{"limit 1 is the whole input", "A | B", `\|`, 1, "/", "A | B"},
		{"blank parts are dropped by each", "|A||B|", `\|`, 10, ",", "A,B"},
		{"no separator", "solo", `\|`, 6, "/", "solo"},
		{"no join takes the first non-empty part", " | x | y", `\|`, 6, "", "x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, ok := Execute(regexSplitSpecForTest("{src}", tc.pattern, tc.limit, tc.join), Input{Body: `{"s":` + jsonQuoteForTest(tc.src) + `}`, URL: "https://example.com/"}, ExecuteOptions{})
			if !ok || doc.Title != tc.want {
				t.Fatalf("ok=%v title=%q, want %q", ok, doc.Title, tc.want)
			}
		})
	}
}

func TestRegexSplitInputCapAndLinearTime(t *testing.T) {
	// A blank expansion and an expansion over the cap split into nothing.
	if got := evalRegexSplit(RegexSplitSpec{Template: "{x}", Pattern: `\|`, Limit: 6}, func(string) string { return "" }); got != nil {
		t.Fatalf("blank: %v", got)
	}
	over := strings.Repeat("a|", MaxRegexSplitInputBytes/2+1)
	if got := evalRegexSplit(RegexSplitSpec{Template: "{x}", Pattern: `\|`, Limit: 6}, func(string) string { return over }); got != nil {
		t.Fatalf("over the cap: %d parts", len(got))
	}
	// At the cap, the part count stays bounded by limit (and by MaxRegexSplitParts when limit is out of range).
	at := strings.Repeat("|", MaxRegexSplitInputBytes)
	start := time.Now()
	for _, lim := range []int{1, MaxRegexSplitParts, 0, 1 << 20} {
		got := evalRegexSplit(RegexSplitSpec{Template: "{x}", Pattern: `\s*\|\s*`, Limit: lim}, func(string) string { return at })
		if len(got) > MaxRegexSplitParts {
			t.Fatalf("limit %d: %d parts", lim, len(got))
		}
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestValidateRegexSplit(t *testing.T) {
	each := &VarSpec{Paths: []string{"_value"}}
	ok := VarSpec{RegexSplit: &RegexSplitSpec{Template: "{t}", Pattern: `\|`, Limit: 6}, Each: each}
	if r := ValidateRegexSplit(ok); r != "" {
		t.Fatalf("valid spec rejected: %s", r)
	}
	bad := map[string]VarSpec{
		"regexSplit.template is required":              {RegexSplit: &RegexSplitSpec{Template: " ", Pattern: `\|`, Limit: 6}, Each: each},
		"regexSplit.template must be <= 512 bytes":     {RegexSplit: &RegexSplitSpec{Template: strings.Repeat("x", 513), Pattern: `\|`, Limit: 6}, Each: each},
		"regexSplit.pattern":                           {RegexSplit: &RegexSplitSpec{Template: "{t}", Pattern: `(`, Limit: 6}, Each: each},
		"must not match the empty string":              {RegexSplit: &RegexSplitSpec{Template: "{t}", Pattern: `\s*`, Limit: 6}, Each: each},
		"regexSplit.limit must be 1..64":               {RegexSplit: &RegexSplitSpec{Template: "{t}", Pattern: `\|`, Limit: 65}, Each: each},
		"regexSplit requires each":                     {RegexSplit: &RegexSplitSpec{Template: "{t}", Pattern: `\|`, Limit: 6}},
		"regexSplit cannot be combined with paths":     {RegexSplit: &RegexSplitSpec{Template: "{t}", Pattern: `\|`, Limit: 6}, Each: each, Paths: []string{"a"}},
		"cannot be combined with paths, embeddedPaths": {RegexSplit: &RegexSplitSpec{Template: "{t}", Pattern: `\|`, Limit: 6}, Each: each, Template: "{t}"},
	}
	for want, v := range bad {
		if r := ValidateRegexSplit(v); !strings.Contains(r, want) {
			t.Errorf("got %q, want it to contain %q", r, want)
		}
	}
}

func TestToIntStep(t *testing.T) {
	cases := []struct{ in, strict, trunc string }{
		{"12", "12", "12"},
		{" +12 ", "12", "12"},
		{"-3", "-3", "-3"},
		{"007", "7", "7"},
		{"1.5", "", "1"},
		{"30.9", "", "30"},
		{"-30.9", "", "-30"},
		{"1e3", "", "1000"},
		{"1_000", "", "1000"}, // ParseFloat reads Go numeric-literal syntax (unreachable from a JSON number)
		{"0x1p4", "", "16"},
		{"NaN", "", ""},
		{"Inf", "", ""},
		{"1e400", "", ""},
		{"9223372036854775807", "9223372036854775807", "9223372036854775807"},
		{"-9223372036854775808", "-9223372036854775808", "-9223372036854775808"},
		{"9223372036854775808", "", ""},
		{"9.3e18", "", ""},
		{"", "", ""},
		{"  ", "", ""},
		{"12 apples", "", ""},
		{"١٢", "", ""},
		{strings.Repeat("1", MaxToIntInputBytes+1), "", ""},
	}
	for _, tc := range cases {
		if got := evalToIntStep(tc.in, StepSpec{Op: "toInt"}); got != tc.strict {
			t.Errorf("strict(%q) = %q, want %q", tc.in, got, tc.strict)
		}
		if got := evalToIntStep(tc.in, StepSpec{Op: "toInt", Mode: "strict"}); got != tc.strict {
			t.Errorf("mode strict(%q) = %q, want %q", tc.in, got, tc.strict)
		}
		if got := evalToIntStep(tc.in, StepSpec{Op: "toInt", Mode: "truncate"}); got != tc.trunc {
			t.Errorf("truncate(%q) = %q, want %q", tc.in, got, tc.trunc)
		}
	}
	for _, m := range []string{"", "strict", "truncate"} {
		if r := ValidateToIntStep(StepSpec{Op: "toInt", Mode: m}); r != "" {
			t.Errorf("mode %q rejected: %s", m, r)
		}
	}
	if r := ValidateToIntStep(StepSpec{Op: "toInt", Mode: "round"}); r == "" {
		t.Error("mode round accepted")
	}
}

func TestToIntThroughExecute(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"n": {Paths: []string{"n"}, Steps: []StepSpec{{Op: "toInt", Mode: "truncate"}}},
			"s": {Paths: []string{"s"}, Steps: []StepSpec{{Op: "toInt"}}},
		},
		Emit: EmitSpec{TitleTemplate: "{n}/{s}"},
	}
	doc, ok := Execute(spec, Input{Body: `{"n":30.7,"s":" 42 "}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc.Title != "30/42" {
		t.Fatalf("ok=%v title=%q", ok, doc.Title)
	}
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }
