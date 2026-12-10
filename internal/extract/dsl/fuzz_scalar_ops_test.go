package dsl

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzDSLScalarOps drives the PRIMITIVES-RFC P2 scalar steps (`regex`, `math`, `joinNonEmpty`,
// `urlEncode` / `urlDecode`) with arbitrary patterns, operands and inputs.
// Invariants: nothing panics; every output stays within MaxScalarOutputBytes; `math` never emits NaN, Inf or
// a value that does not parse back as a finite float; `decimals` output has exactly that many fraction
// digits; `regex` match mode returns the input or ""; capture output is a substring of the input; and
// urlEncode followed by urlDecode (same mode) round-trips valid UTF-8.
func FuzzDSLScalarOps(f *testing.F) {
	f.Add("10.1234/abc", `^10\.\d{4,9}/\S+$`, "match", 0, "", "max", "{a}", "7", 2, "a b&c/d", ", ")
	f.Add("GAO-24-105", `GAO-(\d+)-(\d+)`, "capture", 2, "", "mul", ".", "100", 2, "x y", "")
	f.Add("2024-05-06", `(\d{4})-(\d{2})-(\d{2})`, "replace", 0, "$3/$2/$1", "round", ".", "", 3, "%zz", " | ")
	f.Add("aaaa", `a*`, "replace", 0, "bb", "div", "1", "0", -1, "a+b%20c", "-")
	f.Add("-2.5", `(?i)x`, "capture", 0, "", "abs", "", "", 0, "", "")
	f.Add("1e308", `.`, "match", 0, "", "mul", ".", "10", 6, "/", ",")
	f.Add("NaN", `\bword\b`, "replace", 0, "${1}", "add", "+Inf", "{b}", 1, "é ü", "")
	f.Fuzz(func(t *testing.T, in, pattern, mode string, group int, to, fn, arg1, arg2 string, decimals int, urlIn, sep string) {
		if len(in) > 1<<16 || len(pattern) > 1<<10 || len(to) > 1<<10 || len(urlIn) > 1<<12 {
			return
		}
		vars := map[string]string{"a": arg2, "b": in}
		lookup := func(k string) string { return vars[k] }
		run := func(cur string, st StepSpec) string {
			out := ScalarToString(runStepPipeline(cur, []StepSpec{st}, nil, lookup, "https://example.com/", ExecuteOptions{}))
			if len(out) > MaxScalarOutputBytes {
				t.Fatalf("%s output %d bytes exceeds MaxScalarOutputBytes", st.Op, len(out))
			}
			return out
		}

		// regex: validated specs only reach production, but unvalidated ones must still be safe.
		rx := StepSpec{Op: "regex", Pattern: pattern, Mode: mode, Group: group, To: to}
		valid := ValidateScalarStep(rx) == nil
		got := run(in, rx)
		if valid && len(in) <= MaxRegexInputBytes {
			switch mode {
			case "", "match":
				if got != "" && got != in {
					t.Fatalf("regex match returned %q, want input or empty", got)
				}
			case "capture":
				if !strings.Contains(in, got) {
					t.Fatalf("regex capture %q is not a substring of the input", got)
				}
			}
		}

		// math: never NaN/Inf; fixed decimals have exactly that many fraction digits.
		var dec *int
		if decimals >= 0 {
			dec = &decimals
		}
		ms := StepSpec{Op: "math", Fn: fn, Args: []string{arg1, arg2}, Decimals: dec}
		if arg1 == "" && arg2 == "" {
			ms.Args = nil
		}
		mOut := run(in, ms)
		if mOut != "" {
			v, err := strconv.ParseFloat(mOut, 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("math %s emitted non-finite %q (err %v)", fn, mOut, err)
			}
			if ValidateScalarStep(ms) == nil && dec != nil {
				frac := ""
				if i := strings.IndexByte(mOut, '.'); i >= 0 {
					frac = mOut[i+1:]
				}
				if len(frac) != *dec {
					t.Fatalf("math decimals=%d emitted %q", *dec, mOut)
				}
			}
		}

		// joinNonEmpty: exactly the trimmed, non-empty values joined by sep (default " "); blanks never add a separator.
		js := StepSpec{Op: "joinNonEmpty", Values: []string{"{a}", "{b}", arg1}, Sep: sep}
		jOut := run("", js)
		var parts []string
		for _, v := range []string{arg2, in, expandPlainTemplate(arg1, lookup)} {
			if s := strings.TrimSpace(v); s != "" {
				parts = append(parts, s)
			}
		}
		wantSep := sep
		if wantSep == "" {
			wantSep = " "
		}
		if want := strings.Join(parts, wantSep); len(want) < MaxScalarOutputBytes && utf8.ValidString(want) && jOut != want {
			t.Fatalf("joinNonEmpty %q: got %q want %q", sep, jOut, want)
		}

		// urlEncode / urlDecode round-trip in all three modes.
		for _, m := range []string{"query", "path", "component"} {
			enc := run(urlIn, StepSpec{Op: "urlEncode", Mode: m})
			if len(enc) < MaxScalarOutputBytes && utf8.ValidString(urlIn) {
				if dec := run(enc, StepSpec{Op: "urlDecode", Mode: m}); dec != urlIn {
					t.Fatalf("urlEncode/urlDecode %s round-trip: %q -> %q -> %q", m, urlIn, enc, dec)
				}
			}
			_ = run(urlIn, StepSpec{Op: "urlDecode", Mode: m})
		}
	})
}
