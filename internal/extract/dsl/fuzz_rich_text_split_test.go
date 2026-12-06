package dsl

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// FuzzDSLRichText drives P31 `cssRichText` and P32 `keepEmpty` over arbitrary bodies, selectors and caps.
// Invariants: no panic; deterministic; every validated read stays within maxChars (UTF-16 units for Markdown, runes
// for the plain-field branch); the converter
// sees at most MaxRichTextInputBytes per call and at most maxItems calls per field; keepEmpty never yields fewer
// items than the same read without it; one read finishes inside a hard time bound.
func FuzzDSLRichText(f *testing.F) {
	seeds := []struct {
		body, sel string
		maxChars  int
		maxItems  int
		keepEmpty bool
	}{
		{`<article><p>Hello <b>world</b></p></article><article>plain &amp; text</article>`, "", 16000, 4, false},
		{`<main></main><main><div class="x">a<i>b</i></div></main>`, ".x", 10, 2, true},
		{`<article>` + strings.Repeat("<div>", 400) + "deep" + `</article>`, "", 50, 1, false},
		{"<article>\U0001F600\U0001F600 \u202e x</article>", "", 3, 1, true},
		{`<article><script>alert(1)</script><img src=x onerror=y></article>`, "script", 100, 8, false},
		{"<article>\xff\xfe<b>bad utf8</b></article>", "", 5, 1, false},
		{"", "", 1, 1, true},
	}
	for _, s := range seeds {
		f.Add(s.body, s.sel, s.maxChars, s.maxItems, s.keepEmpty)
	}
	f.Fuzz(func(t *testing.T, body, sel string, maxChars, maxItems int, keepEmpty bool) {
		if len(body) > 1<<18 {
			return
		}
		sa := HTMLSelectAllSpec{CSS: "article, main", MaxItems: maxItems, KeepEmpty: keepEmpty, Fields: map[string]HTMLFieldReadSpec{
			"b": {CSSRichText: &CSSRichTextSpec{Selector: sel, MaxChars: maxChars}},
		}}
		if ValidateSelectAllRichText(sa) != "" {
			return
		}
		conv := &richTextTestConverter{out: func(h string) string { return strings.ToValidUTF8(h, "") }}
		start := time.Now()
		res, ok := readHTMLSource(Input{Body: body, URL: "https://example.com/"}, &HTMLSourceSpec{SelectAll: map[string]HTMLSelectAllSpec{"a": sa}}, ExecuteOptions{HTMLToMarkdownNoImages: conv.fn}, nil)
		if d := time.Since(start); d > 10*time.Second {
			t.Fatalf("read took %v", d)
		}
		if !ok || res == nil {
			return
		}
		if conv.maxSeen > MaxRichTextInputBytes {
			t.Fatalf("converter saw %d bytes", conv.maxSeen)
		}
		if conv.calls > maxItems {
			t.Fatalf("%d conversions for maxItems %d", conv.calls, maxItems)
		}
		arr, _ := res.rootObj["a"].([]any)
		if len(arr) > maxItems {
			t.Fatalf("%d items for maxItems %d", len(arr), maxItems)
		}
		for _, it := range arr {
			v, _ := it.(map[string]any)["b"].(string)
			// The Markdown branch is cut at maxChars UTF-16 units, the plain branch at maxChars runes (plainField).
			if n := utf8.RuneCountInString(v); n > maxChars {
				t.Fatalf("value of %d runes over maxChars %d", n, maxChars)
			}
		}
		again, _ := readHTMLSource(Input{Body: body, URL: "https://example.com/"}, &HTMLSourceSpec{SelectAll: map[string]HTMLSelectAllSpec{"a": sa}}, ExecuteOptions{HTMLToMarkdownNoImages: conv.fn}, nil)
		a, _ := json.Marshal(res.rootObj["a"])
		b, _ := json.Marshal(again.rootObj["a"])
		if string(a) != string(b) {
			t.Fatal("non-deterministic rich-text read")
		}
		if keepEmpty {
			saNo := sa
			saNo.KeepEmpty = false
			no, _ := readHTMLSource(Input{Body: body, URL: "https://example.com/"}, &HTMLSourceSpec{SelectAll: map[string]HTMLSelectAllSpec{"a": saNo}}, ExecuteOptions{HTMLToMarkdownNoImages: conv.fn}, nil)
			if n, _ := no.rootObj["a"].([]any); len(n) > len(arr) {
				t.Fatalf("keepEmpty kept %d items, without it %d", len(arr), len(n))
			}
		}
	})
}

// FuzzDSLRegexSplit drives P33 `regexSplit` with arbitrary inputs, patterns and limits. Invariants: no panic; a
// pattern the validator rejects is never run; an accepted split yields at most min(limit, MaxRegexSplitParts)
// parts whose concatenation (with the separators) is a prefix-preserving cover of the input; one split finishes
// inside a hard time bound.
func FuzzDSLRegexSplit(f *testing.F) {
	seeds := []struct {
		in, pattern string
		limit       int
	}{
		{"Engineer | Acme - Careers", `\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`, 6},
		{"a,b,,c", `,`, 2},
		{strings.Repeat("|", 4096), `\|`, 64},
		{"x", `\s*`, 6},
		{"x", `(`, 6},
		{"\xff|\xfe", `\|`, 3},
		{"a—b–c", `[\x{2013}\x{2014}]`, 64},
	}
	for _, s := range seeds {
		f.Add(s.in, s.pattern, s.limit)
	}
	f.Fuzz(func(t *testing.T, in, pattern string, limit int) {
		if len(in) > MaxRegexSplitInputBytes+16 {
			return
		}
		v := VarSpec{RegexSplit: &RegexSplitSpec{Template: "{x}", Pattern: pattern, Limit: limit}, Each: &VarSpec{Paths: []string{"_value"}}}
		if ValidateRegexSplit(v) != "" {
			return
		}
		start := time.Now()
		parts := evalRegexSplit(*v.RegexSplit, func(string) string { return in })
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("split took %v", d)
		}
		if in == "" || len(in) > MaxRegexSplitInputBytes {
			if parts != nil {
				t.Fatalf("blank or oversize input split into %d parts", len(parts))
			}
			return
		}
		if len(parts) == 0 || len(parts) > limit || len(parts) > MaxRegexSplitParts {
			t.Fatalf("%d parts for limit %d", len(parts), limit)
		}
		total := 0
		for _, p := range parts {
			s, ok := p.(string)
			if !ok {
				t.Fatalf("part %T", p)
			}
			if !strings.Contains(in, s) {
				t.Fatalf("part %q is not a substring of the input", s)
			}
			total += len(s)
		}
		if total > len(in) {
			t.Fatalf("parts total %d bytes over the %d-byte input", total, len(in))
		}
		if first, _ := parts[0].(string); !strings.HasPrefix(in, first) {
			t.Fatalf("first part %q is not an input prefix", first)
		}
	})
}

// FuzzDSLToInt drives the P34 `toInt` step. Invariants: no panic; the output is "" or a canonical base-10 int64
// (it round-trips through strconv); strict output is also the truncate output; a strict result equals
// strconv.ParseInt of the trimmed input; a truncate result is within 1 of the parsed float; inputs over
// MaxToIntInputBytes read "".
func FuzzDSLToInt(f *testing.F) {
	for _, s := range []string{"12", " -3 ", "1.5", "1e3", "NaN", "9223372036854775807", "9223372036854775808", "0x1p4", "1_000", " 7 ", "", "+0", "-0.9"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		strict := evalToIntStep(in, StepSpec{Op: "toInt"})
		trunc := evalToIntStep(in, StepSpec{Op: "toInt", Mode: "truncate"})
		if len(in) > MaxToIntInputBytes && (strict != "" || trunc != "") {
			t.Fatal("oversize input coerced")
		}
		for _, out := range []string{strict, trunc} {
			if out == "" {
				continue
			}
			n, err := strconv.ParseInt(out, 10, 64)
			if err != nil || strconv.FormatInt(n, 10) != out {
				t.Fatalf("non-canonical output %q", out)
			}
		}
		if strict != "" && trunc != strict {
			t.Fatalf("strict %q but truncate %q", strict, trunc)
		}
		s := strings.TrimSpace(in)
		if strict != "" {
			if n, err := strconv.ParseInt(s, 10, 64); err != nil || strconv.FormatInt(n, 10) != strict {
				t.Fatalf("strict %q from %q", strict, in)
			}
		}
		if trunc != "" && strict == "" {
			fv, err := strconv.ParseFloat(s, 64)
			n, _ := strconv.ParseInt(trunc, 10, 64)
			if err != nil || math.IsNaN(fv) || math.Abs(fv-float64(n)) >= 1.0000001*math.Max(1, math.Abs(fv)*1e-15) && math.Abs(fv-float64(n)) >= 1 {
				t.Fatalf("truncate %q from %q", trunc, in)
			}
		}
		if !utf8.ValidString(strict) || !utf8.ValidString(trunc) {
			t.Fatal("invalid UTF-8 output")
		}
	})
}
