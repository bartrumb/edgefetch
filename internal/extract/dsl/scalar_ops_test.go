package dsl

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func intp(i int) *int { return &i }

// TestScalarOpsTable covers the PRIMITIVES-RFC P2 step family: regex, math, joinNonEmpty, urlEncode/urlDecode.
func TestScalarOpsTable(t *testing.T) {
	vars := map[string]string{"total": "40", "itemsLen": "25", "city": "Springfield", "state": "", "zip": "97401", "neg": "-2.5", "bad": "abc", "nan": "NaN", "inf": "+Inf"}
	lookup := func(k string) string { return vars[k] }
	cases := []struct {
		name string
		in   string
		st   StepSpec
		want string
	}{
		// regex
		{"regex match keeps", "10.1234/abc", StepSpec{Op: "regex", Pattern: `^10\.\d{4,9}/\S+$`, Mode: "match"}, "10.1234/abc"},
		{"regex match drops", "11.1/x", StepSpec{Op: "regex", Pattern: `^10\.\d{4,9}/\S+$`, Mode: "match"}, ""},
		{"regex default mode is match", "abc", StepSpec{Op: "regex", Pattern: `b`}, "abc"},
		{"regex capture group", "GAO-24-105", StepSpec{Op: "regex", Pattern: `GAO-(\d+)-(\d+)`, Mode: "capture", Group: 2}, "105"},
		{"regex capture whole", "id=42;", StepSpec{Op: "regex", Pattern: `\d+`, Mode: "capture"}, "42"},
		{"regex capture no match", "none", StepSpec{Op: "regex", Pattern: `\d+`, Mode: "capture"}, ""},
		{"regex capture ignoreCase", "ORCID 0000-0002", StepSpec{Op: "regex", Pattern: `orcid (\S+)`, Mode: "capture", Group: 1, IgnoreCase: true}, "0000-0002"},
		{"regex replace expand", "Engineer (Remote) - Req 123", StepSpec{Op: "regex", Pattern: `\s*-\s*Req \d+$`, Mode: "replace", To: ""}, "Engineer (Remote)"},
		{"regex replace groups", "2024-05-06", StepSpec{Op: "regex", Pattern: `(\d{4})-(\d{2})-(\d{2})`, Mode: "replace", To: "$3/$2/$1"}, "06/05/2024"},
		// math
		{"math max", "", StepSpec{Op: "math", Fn: "max", Args: []string{"{total}", "{itemsLen}", "0"}}, "40"},
		{"math min skips non-numeric", "", StepSpec{Op: "math", Fn: "min", Args: []string{"{bad}", "{itemsLen}", "{state}"}}, "25"},
		{"math add", "", StepSpec{Op: "math", Fn: "add", Args: []string{"1.5", "{neg}"}}, "-1"},
		{"math sub left fold", "", StepSpec{Op: "math", Fn: "sub", Args: []string{"10", "3", "2"}}, "5"},
		{"math mul current value", "0.1235", StepSpec{Op: "math", Fn: "mul", Args: []string{".", "100"}, Decimals: intp(2)}, "12.35"},
		{"math div", "", StepSpec{Op: "math", Fn: "div", Args: []string{"7", "2"}}, "3.5"},
		{"math div by zero is empty", "", StepSpec{Op: "math", Fn: "div", Args: []string{"7", "0"}}, ""},
		{"math round decimals", "2.375", StepSpec{Op: "math", Fn: "round", Decimals: intp(2)}, "2.38"},
		{"math round half away from zero", "-2.5", StepSpec{Op: "math", Fn: "round"}, "-3"},
		{"math abs current value", "-4", StepSpec{Op: "math", Fn: "abs"}, "4"},
		{"math missing subject is empty", "", StepSpec{Op: "math", Fn: "mul", Args: []string{".", "100"}}, ""},
		{"math non-numeric subject is empty", "n/a", StepSpec{Op: "math", Fn: "add"}, ""},
		{"math NaN arg rejected", "", StepSpec{Op: "math", Fn: "max", Args: []string{"{nan}", "{inf}"}}, ""},
		{"math overflow rejected", "", StepSpec{Op: "math", Fn: "mul", Args: []string{"1e308", "10"}}, ""},
		{"math no operands", "", StepSpec{Op: "math", Fn: "max", Args: []string{"{state}"}}, ""},
		{"math negative zero", "", StepSpec{Op: "math", Fn: "mul", Args: []string{"-1", "0"}}, "0"},
		{"math fixed decimals", "", StepSpec{Op: "math", Fn: "add", Args: []string{"1"}, Decimals: intp(3)}, "1.000"},
		// joinNonEmpty
		{"joinNonEmpty skips empty", "", StepSpec{Op: "joinNonEmpty", Values: []string{"{city}", "{state}", "{zip}"}, Sep: ", "}, "Springfield, 97401"},
		{"joinNonEmpty all empty", "", StepSpec{Op: "joinNonEmpty", Values: []string{"{state}", " "}, Sep: ", "}, ""},
		{"joinNonEmpty default sep", "", StepSpec{Op: "joinNonEmpty", Values: []string{"a", "b"}}, "a b"},
		// urlEncode / urlDecode
		{"urlEncode query default", "a b&c/d", StepSpec{Op: "urlEncode"}, "a+b%26c%2Fd"},
		{"urlEncode path", "a b&c/d", StepSpec{Op: "urlEncode", Mode: "path"}, "a%20b&c%2Fd"},
		{"urlDecode query", "a+b%26c", StepSpec{Op: "urlDecode"}, "a b&c"},
		{"urlDecode path keeps plus", "a+b%20c", StepSpec{Op: "urlDecode", Mode: "path"}, "a+b c"},
		{"urlDecode invalid is empty", "%zz", StepSpec{Op: "urlDecode"}, ""},
		{"urlDecode invalid UTF-8 is empty", "a%85b", StepSpec{Op: "urlDecode"}, ""},
		{"urlDecode UTF-8", "caf%C3%A9", StepSpec{Op: "urlDecode"}, "café"},
	}
	for _, tc := range cases {
		got := ScalarToString(runStepPipeline(tc.in, []StepSpec{tc.st}, nil, lookup, "https://example.com/", ExecuteOptions{}))
		if got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

// TestMathDecimalsMatchFmt: fixed `decimals` format the binary result exactly like fmt's %.Nf, so a migrated
// Go formatter that used fmt.Sprintf("%.2f", v*100) stays byte-identical.
func TestMathDecimalsMatchFmt(t *testing.T) {
	lookup := func(string) string { return "" }
	for _, v := range []float64{0.12345, 0.97321, 0.00042, 1, 0.5, 0.125, 0.995, 123456.789} {
		for d := 0; d <= MaxMathDecimals; d++ {
			in := strconv.FormatFloat(v, 'g', -1, 64)
			got := ScalarToString(runStepPipeline(in, []StepSpec{{Op: "math", Fn: "mul", Args: []string{".", "100"}, Decimals: intp(d)}}, nil, lookup, "", ExecuteOptions{}))
			if want := fmt.Sprintf("%.*f", d, v*100); got != want {
				t.Errorf("mul(%v,100) decimals=%d: got %q want %q", v, d, got, want)
			}
		}
	}
}

func TestScalarOpsBounds(t *testing.T) {
	big := strings.Repeat("a", MaxRegexInputBytes+10)
	got := ScalarToString(runStepPipeline(big, []StepSpec{{Op: "regex", Pattern: "a", Mode: "replace", To: "bb"}}, nil, func(string) string { return "" }, "", ExecuteOptions{}))
	if len(got) > MaxScalarOutputBytes {
		t.Fatalf("regex replace output %d bytes exceeds the scalar cap", len(got))
	}
	if ScalarToString(runStepPipeline(big, []StepSpec{{Op: "regex", Pattern: "a$", Mode: "match"}}, nil, func(string) string { return "" }, "", ExecuteOptions{})) != "" {
		t.Fatal("regex must reject input over MaxRegexInputBytes")
	}
	// An invalid pattern reaching the runtime (unvalidated spec) yields empty, never a panic.
	if ScalarToString(runStepPipeline("x", []StepSpec{{Op: "regex", Pattern: "("}}, nil, func(string) string { return "" }, "", ExecuteOptions{})) != "" {
		t.Fatal("invalid regex must yield empty")
	}
	for _, st := range []StepSpec{
		{Op: "regex", Pattern: ""},
		{Op: "regex", Pattern: strings.Repeat("a", MaxRegexPatternBytes+1)},
		{Op: "regex", Pattern: "("},
		{Op: "regex", Pattern: "a", Mode: "bogus"},
		{Op: "regex", Pattern: "(a)", Mode: "capture", Group: 2},
		{Op: "regex", Pattern: "a", Mode: "capture", Group: -1},
		{Op: "math", Fn: "pow"},
		{Op: "math", Fn: "add", Args: make([]string, MaxMathArgs+1)},
		{Op: "math", Fn: "add", Decimals: intp(7)},
		{Op: "joinNonEmpty", Values: make([]string, MaxJoinNonEmptyValues+1)},
		{Op: "joinNonEmpty"},
		{Op: "urlEncode", Mode: "fragment"},
	} {
		if err := ValidateScalarStep(st); err == nil {
			t.Errorf("ValidateScalarStep accepted %+v", st)
		}
	}
	for _, st := range []StepSpec{
		{Op: "regex", Pattern: "(a)(b)", Mode: "capture", Group: 2},
		{Op: "math", Fn: "round", Decimals: intp(6)},
		{Op: "joinNonEmpty", Values: []string{"{a}"}},
		{Op: "urlDecode", Mode: "path"},
		{Op: "trim"},
	} {
		if err := ValidateScalarStep(st); err != nil {
			t.Errorf("ValidateScalarStep rejected %+v: %v", st, err)
		}
	}
}

// TestLenOfVar: `lenOf` counts array elements or object keys at a path; anything else is empty.
func TestLenOfVar(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"n":     {LenOf: "items"},
			"keys":  {LenOf: "meta"},
			"none":  {LenOf: "missing"},
			"str":   {LenOf: "title"},
			"total": {Paths: []string{"total"}},
			"best":  {LenOf: "items", Steps: []StepSpec{{Op: "math", Fn: "max", Args: []string{".", "{total}"}}}},
		},
		Emit: EmitSpec{TitleTemplate: "{n}|{keys}|{none}|{str}|{best}"},
	}
	doc, ok := Execute(spec, Input{Body: `{"items":[1,2,3],"meta":{"a":1,"b":2},"title":"x","total":10}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc.Title != "3|2|||10" {
		t.Fatalf("lenOf title = %q ok=%v", doc.Title, ok)
	}
}

// TestPaginationTotalVar: `pagination.totalVar` takes the total from a computed var (e.g. max(meta total, len)).
func TestPaginationTotalVar(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"n":     {LenOf: "items"},
			"total": {Paths: []string{"total"}, Steps: []StepSpec{{Op: "math", Fn: "max", Args: []string{".", "{n}"}}}},
		},
		Emit: EmitSpec{
			TitleTemplate: "T",
			Sections:      []SectionSpec{{ArrayPath: "items", ItemVars: map[string]VarSpec{"v": {Paths: []string{"v"}}}, ItemTemplate: "- {v}", RecordFields: map[string]string{"v": "{v}"}}},
			Pagination:    &PaginationSpec{TotalVar: "total"},
		},
	}
	for _, tc := range []struct {
		body      string
		total     int
		truncated bool
	}{
		{`{"total":"1","items":[{"v":"a"},{"v":"b"}]}`, 2, false},
		{`{"total":9,"items":[{"v":"a"},{"v":"b"}]}`, 9, true},
	} {
		doc, ok := Execute(spec, Input{Body: tc.body, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok || doc.Total == nil || *doc.Total != tc.total || doc.Truncated == nil || *doc.Truncated != tc.truncated {
			t.Fatalf("%s: total/truncated = %v/%v ok=%v", tc.body, doc.Total, doc.Truncated, ok)
		}
	}
}
