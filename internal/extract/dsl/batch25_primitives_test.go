package dsl

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEvalURLSlugTitle(t *testing.T) {
	cases := []struct {
		name string
		url  string
		step StepSpec
		want string
	}{
		{"hyphen and underscore slug with html ext", "https://example.com/news/PKCE-Best_Practices.html", StepSpec{Op: "urlSlugTitle"}, "PKCE Best Practices"},
		{"skips trailing numeric id to earlier slug", "https://community.example.com/t5/Security-Guides/2560737", StepSpec{Op: "urlSlugTitle"}, "Security Guides"},
		{"skips built-in stop words right to left", "https://store.example.com/ccstore/v1/products/search.json", StepSpec{Op: "urlSlugTitle"}, "store.example.com"},
		{"skips short or digit-only segments", "https://api.example.org/v2/ab/12/9999", StepSpec{Op: "urlSlugTitle"}, "api.example.org"},
		{"extra stop words in values", "https://api.eia.gov/v2/electricity/rto/data.json", StepSpec{Op: "urlSlugTitle", Values: []string{"DATA", "rto"}}, "electricity"},
		{"percent-decoded UTF-8 with uppercase HTML ext", "https://news.example.org/2026/%C4%B0stanbul-Transit-Plan.HTML", StepSpec{Op: "urlSlugTitle"}, "İstanbul Transit Plan"},
		{"custom maxChars cap", "https://example.org/very-long-article-slug-title", StepSpec{Op: "urlSlugTitle", MaxChars: 9}, "very long"},
		{"trailing dot stripped on hostname fallback", "https://Example.COM./api/v3/all", StepSpec{Op: "urlSlugTitle"}, "example.com"},
		{"oversized input rejected cleanly", "https://example.com/" + strings.Repeat("a", MaxURLSlugInputBytes+10), StepSpec{Op: "urlSlugTitle"}, ""},
		{"empty input", "   ", StepSpec{Op: "urlSlugTitle"}, ""},
	}
	for _, tc := range cases {
		if got := EvalURLSlugTitle(tc.url, tc.step, nil); got != tc.want {
			t.Errorf("%s: EvalURLSlugTitle(%q) = %q, want %q", tc.name, tc.url, got, tc.want)
		}
	}

	if msg := ValidateURLSlugTitleStep(StepSpec{Op: "urlSlugTitle", Values: []string{"data"}}); msg != "" {
		t.Errorf("valid urlSlugTitle rejected: %s", msg)
	}
	if msg := ValidateURLSlugTitleStep(StepSpec{Op: "urlSlugTitle", Values: []string{"  "}}); !strings.Contains(msg, URLSlugTitleErrValues) {
		t.Errorf("blank stop word: got %q", msg)
	}
	if msg := ValidateURLSlugTitleStep(StepSpec{Op: "urlSlugTitle", MaxChars: -1}); !strings.Contains(msg, URLSlugTitleErrMaxChars) {
		t.Errorf("negative maxChars: got %q", msg)
	}
}

func TestFormatDateCommunityFormats(t *testing.T) {
	// 1. Named DateLayoutTable rows: aspNetDate and mdyTime.
	layoutCases := []struct {
		name string
		raw  any
		spec DateFormatSpec
		want string
	}{
		{"aspNetDate isoDate UTC", "/Date(1751328000000)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Output: "isoDate"}, "2025-07-01"},
		{"aspNetDate isoDateTime from offset", "/Date(1751328000000-0400)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Output: "isoDateTime"}, "2025-07-01T00:00:00Z"},
		{"aspNetDate rejects invalid tz hour", "/Date(1751328000000+1500)/", DateFormatSpec{Layouts: []string{"aspNetDate"}}, ""},
		{"aspNetDate rejects invalid tz minute", "/Date(1751328000000-0460)/", DateFormatSpec{Layouts: []string{"aspNetDate"}}, ""},
		{"aspNetDate honors max bound", "/Date(2524608000000)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Max: "2035-12-31"}, ""},
		{"mdyTime and mdy together", "11/28/2026 14:30", DateFormatSpec{Layouts: []string{"mdyTime", "mdy"}, Output: "isoDateTime"}, "2026-11-28T14:30:00Z"},
		{"mdyTime with seconds", "5/4/2026 9:05:30", DateFormatSpec{Layouts: []string{"mdyTime"}, Output: "isoDate"}, "2026-05-04"},
	}
	for _, tc := range layoutCases {
		if got := FormatDateValue(tc.raw, &tc.spec); got != tc.want {
			t.Errorf("%s: FormatDateValue(%v) = %q, want %q", tc.name, tc.raw, got, tc.want)
		}
	}

	// 2. output: communityPassThrough.
	cpSpec := &DateFormatSpec{Output: DateOutputCommunityPassThrough}
	cpCases := []struct {
		in   string
		want string
	}{
		{"/Date(1751328000000-0400)/", "2025-06-30T20:00:00-04:00"},
		{"/Date(1751328000000)/", "2025-07-01"},
		{"/Date(1751328000000+9999)/", ""},
		{"/Date(1751328000000-0499)/", ""},
		{"/Date(-86400000)/", ""},
		{"/Date(2524608000000)/", ""},
		{"2026-11-29T00:01:36.133Z", "2026-11-29"},
		{"2026-11-28 14:30 trailing", "2026-11-28"},
		{"5/4/2026", "2026-05-04"},
		{"5/4/2026 9:30", "2026-05-04 9:30"},
		{"13/4/2026", ""},
		{"not-a-date", ""},
	}
	for _, tc := range cpCases {
		if got := FormatDateValue(tc.in, cpSpec); got != tc.want {
			t.Errorf("communityPassThrough(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := FormatDateValue("raw-label", &DateFormatSpec{Output: DateOutputCommunityPassThrough, OnInvalid: "keep"}); got != "raw-label" {
		t.Errorf("communityPassThrough onInvalid keep = %q, want raw-label", got)
	}
	if msg := ValidateDateFormatSpec(&DateFormatSpec{Output: DateOutputCommunityPassThrough, Layouts: []string{"isoDate"}}); msg == "" {
		t.Error("expected communityPassThrough + layouts to fail validation")
	}
}

func TestUnnestKeepParent(t *testing.T) {
	parents := []map[string]any{
		{"outerId": "p1", "carrier": map[string]any{"dotNumber": 1001, "legalName": "WRAP ONE"}},
		{"outerId": "p2", "dotNumber": 1002, "legalName": "DIRECT TWO"},
		{"outerId": "p3", "carrier": map[string]any{}},
		{"outerId": "p4", "carrier": []any{}},
		{"outerId": "p5", "carrier": "invalid"},
	}

	dropped := applyUnnestStage(parents, UnnestSpec{ChildPath: "carrier"})
	if len(dropped) != 1 || dropped[0]["legalName"] != "WRAP ONE" {
		t.Fatalf("keepParent=false: got %+v, want 1 row", dropped)
	}

	kept := applyUnnestStage(parents, UnnestSpec{
		ChildPath:    "carrier",
		KeepParent:   true,
		ParentFields: map[string]string{"fromOuter": "outerId"},
	})
	if len(kept) != 5 {
		t.Fatalf("keepParent=true: got %d rows (%+v), want 5", len(kept), kept)
	}
	if kept[0]["legalName"] != "WRAP ONE" || kept[0]["fromOuter"] != "p1" {
		t.Errorf("row 0 = %+v", kept[0])
	}
	if kept[1]["legalName"] != "DIRECT TWO" || kept[1]["fromOuter"] != "p2" {
		t.Errorf("row 1 = %+v", kept[1])
	}
	for i, wantOuter := range []string{"p1", "p2", "p3", "p4", "p5"} {
		if kept[i]["fromOuter"] != wantOuter {
			t.Errorf("order broken at %d: got %v, want %s", i, kept[i]["fromOuter"], wantOuter)
		}
	}
}

func TestPreferWhereWhenAndFallbackFirst(t *testing.T) {
	spec := Spec{
		DSL:    2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"winCode": {
				Paths: []string{"taxonomies"},
				PreferWhere: &PreferWhereSpec{
					When:          &ConditionSpec{Field: "primary", FieldTypes: []string{"bool"}, Op: "truthy"},
					FallbackFirst: true,
				},
				SubField: "code",
			},
			"winLic": {
				Paths: []string{"taxonomies"},
				PreferWhere: &PreferWhereSpec{
					When:          &ConditionSpec{Field: "primary", FieldTypes: []string{"bool"}, Op: "truthy"},
					FallbackFirst: true,
				},
				SubField: "license",
			},
			"locCity": {
				Paths: []string{"addresses"},
				PreferWhere: &PreferWhereSpec{
					When:          &ConditionSpec{Field: "address_purpose", Op: "equals", Value: "LOCATION", IgnoreCase: true},
					FallbackFirst: true,
				},
				SubField: "city",
			},
			"strictCity": {
				Paths: []string{"addresses"},
				PreferWhere: &PreferWhereSpec{
					When: &ConditionSpec{Field: "address_purpose", Op: "equals", Value: "BILLING", IgnoreCase: true},
				},
				SubField: "city",
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "{winCode}|{winLic}|{locCity}|{strictCity}",
		},
	}

	// Case 1: primary element wins as a whole (empty license on winner does NOT fall back to element 0).
	doc1, ok := Execute(spec, Input{
		Body: `{"taxonomies":[{"code":"OLD","license":"LIC-0","primary":false},{"code":"NEW","license":"","primary":true}],"addresses":[null,"scalar",{"address_purpose":"mailing","city":"Cambridge"},{"address_purpose":"location","city":"Boston"}]}`,
	}, ExecuteOptions{})
	if !ok || doc1.Title != "NEW||Boston|" {
		t.Fatalf("case 1: ok=%v title=%q, want %q", ok, doc1.Title, "NEW||Boston|")
	}

	// Case 2: no match -> fallbackFirst picks element 0 (and non-object element 0 yields empty subField).
	doc2, ok := Execute(spec, Input{
		Body: `{"taxonomies":[{"code":"FIRST","license":"LIC-1","primary":"true"}],"addresses":["not-an-object",{"address_purpose":"mailing","city":"Skip"}]}`,
	}, ExecuteOptions{})
	if !ok || doc2.Title != "FIRST|LIC-1||" {
		t.Fatalf("case 2: ok=%v title=%q, want %q", ok, doc2.Title, "FIRST|LIC-1||")
	}
}

func FuzzDSLURLSlugTitle(f *testing.F) {
	for _, seed := range []string{
		"https://community.qlik.com/t5/Security-Guides/PKCE-Best-Practices.html",
		"https://store.example.com/ccstore/v1/products/search.json",
		"https://news.example.org/%C4%B0stanbul_Report.XML",
		"https://[::1]:8080/api/v2/all",
		"",
	} {
		f.Add(seed, "data", 160)
	}
	f.Fuzz(func(t *testing.T, rawURL, extraStop string, maxChars int) {
		if maxChars < 0 {
			maxChars = 0
		}
		if maxChars > 500 {
			maxChars = 500
		}
		st := StepSpec{Op: "urlSlugTitle", MaxChars: maxChars}
		if strings.TrimSpace(extraStop) != "" && len(extraStop) <= MaxURLSlugStopWordBytes {
			st.Values = []string{extraStop}
		}
		got := EvalURLSlugTitle(rawURL, st, nil)
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8 output for %q", rawURL)
		}
		if len(got) > MaxScalarOutputBytes {
			t.Fatalf("output exceeded MaxScalarOutputBytes: %d", len(got))
		}
		if again := EvalURLSlugTitle(rawURL, st, nil); again != got {
			t.Fatalf("non-deterministic output: %q vs %q", got, again)
		}
	})
}

func FuzzDSLPreferWhere(f *testing.F) {
	f.Add(`[{"a":"x","v":"1"},{"a":"y","v":"2"}]`, "y", true)
	f.Add(`[null,123,"str",{"a":"Y","v":"9"}]`, "y", false)
	f.Add(`[]`, "x", true)
	f.Fuzz(func(t *testing.T, arrJSON, target string, fbFirst bool) {
		if len(arrJSON) > 64<<10 || len(target) > 128 {
			return
		}
		spec := Spec{
			DSL:    2,
			Source: SourceSpec{Kind: "json"},
			Vars: map[string]VarSpec{
				"p": {
					Paths: []string{"items"},
					PreferWhere: &PreferWhereSpec{
						When:          &ConditionSpec{Field: "a", Op: "equals", Value: target, IgnoreCase: true},
						FallbackFirst: fbFirst,
					},
					SubField: "v",
				},
			},
			Emit: EmitSpec{TitleTemplate: "T:{p}"},
		}
		doc, ok := Execute(spec, Input{Body: `{"items":` + arrJSON + `}`}, ExecuteOptions{})
		if ok && doc != nil && !utf8.ValidString(doc.Title) {
			t.Fatalf("invalid UTF-8 title: %q", doc.Title)
		}
	})
}
