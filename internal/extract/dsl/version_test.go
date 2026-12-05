package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseVersionGrammar(t *testing.T) {
	ok := []struct {
		in         string
		prerelease bool
	}{
		{"1", false},
		{"1.2.3", false},
		{"v1.2.3", false},
		{"V2", false},
		{" 1.0.0 ", false},
		{"2024.11.15.1", false},
		{"1.0.0-rc.1", true},
		{"1.0.0-RC1", true},
		{"2.0.0b1", true},
		{"2.2.0rc1", true},
		{"135.0a1", true},
		{"5.0.0-M2", true},
		{"1.0-SNAPSHOT", true},
		{"0.86.0-preview", true},
		{"1.0.0-alpha+001", true},
		{"1.0.0_beta", true},
		{"1.0.0-1", false},
		{"3.2.post1", false},
		{"4.0.0.RELEASE", false},
		{"2022-11-15", false},
		{"1.2.3-1ubuntu1", false},
		{"1.0.0+build.5", false},
		{"1.0.x", false},
	}
	for _, c := range ok {
		v := ParseVersion(c.in)
		if !v.OK {
			t.Errorf("%q: want parse", c.in)
			continue
		}
		if v.Prerelease() != c.prerelease || IsPrereleaseVersion(c.in) != c.prerelease {
			t.Errorf("%q: prerelease = %v, want %v", c.in, v.Prerelease(), c.prerelease)
		}
	}
	bad := []string{
		"", " ", "v", "latest", "nightly", ".1", "1.", "1..2", "1.0-", "1.0--rc", "1.0+", "1.0+b@d",
		"1.0 beta", "1.0/2", "-1.0", "1.0.0-rc#1", "١.٢",
		strings.Repeat("9", MaxVersionSegmentBytes+1),
		strings.Repeat("1.", MaxVersionSegments) + "1",
		"1.0-" + strings.Repeat("a1", MaxVersionTagParts/2) + ".x",
		"1." + strings.Repeat("0", MaxVersionBytes),
	}
	for _, in := range bad {
		if ParseVersion(in).OK {
			t.Errorf("%q: want parse failure", in)
		}
		if IsPrereleaseVersion(in) {
			t.Errorf("%q: a value that does not parse is never a prerelease", in)
		}
	}
	// The bounds themselves still parse.
	for _, in := range []string{
		strings.Repeat("9", MaxVersionSegmentBytes),
		strings.TrimSuffix(strings.Repeat("1.", MaxVersionSegments), "."),
		"1.0-" + strings.TrimSuffix(strings.Repeat("a.", MaxVersionTagParts), "."),
	} {
		if !ParseVersion(in).OK {
			t.Errorf("%q: at the bound, want parse", in)
		}
	}
}

func TestCompareVersionsOrder(t *testing.T) {
	// Each entry is strictly greater than the one before it.
	ascending := []string{
		"0.9.0",
		"0.84.1",
		"0.85.0-alpha",
		"0.85.0-alpha.1",
		"0.85.0-beta",
		"0.85.0-rc.1",
		"0.85.0-rc.2",
		"0.85.0-rc.10",
		"0.85",
		"0.85.0",
		"v0.85.0",
		"0.85.0-1",
		"0.85.0.post1",
		"0.86.0-preview",
		"1.0",
		"1.10",
		"2022-11-15",
		"2022-12-01",
		"2023",
		strings.Repeat("9", 40),
	}
	for i := 1; i < len(ascending); i++ {
		a, b := ascending[i-1], ascending[i]
		if c := CompareVersions(a, b); c >= 0 {
			t.Errorf("CompareVersions(%q, %q) = %d, want < 0", a, b, c)
		}
		if c := CompareVersions(b, a); c <= 0 {
			t.Errorf("CompareVersions(%q, %q) = %d, want > 0", b, a, c)
		}
	}
	if CompareVersions("1.0.0", "1.0.0") != 0 {
		t.Error("identical strings must tie")
	}
	if CompareVersions("latest", "1.0") >= 0 || CompareVersions("1.0", "latest") <= 0 {
		t.Error("parseable versions sort above values that do not parse")
	}
	if CompareVersions("latest", "nightly") != 0 {
		t.Error("two values that do not parse tie")
	}
}

func TestApplySortVersionDeterministic(t *testing.T) {
	vals := []any{"0.84.1", "latest", "0.86.0-preview", "0.9.0", "v0.85.0", nil, "0.85.0", json.Number("1"), "", "0.85.0-rc.1", "nightly"}
	mk := func(order []int) []map[string]any {
		rows := make([]map[string]any, 0, len(order))
		for _, i := range order {
			rows = append(rows, map[string]any{"v": vals[i], "i": i})
		}
		return rows
	}
	identity := make([]int, len(vals))
	reversed := make([]int, len(vals))
	for i := range vals {
		identity[i] = i
		reversed[i] = len(vals) - 1 - i
	}
	parsedOnly := func(rows []map[string]any) []string {
		var out []string
		for _, r := range rows {
			if s := ScalarToString(r["v"]); ParseVersion(s).OK {
				out = append(out, s)
			}
		}
		return out
	}
	want := []string{"1", "0.86.0-preview", "v0.85.0", "0.85.0", "0.85.0-rc.1", "0.84.1", "0.9.0"}
	for _, dir := range []string{"desc", "asc"} {
		keys := []SortKeySpec{{Field: "v", Dir: dir, Type: "version"}}
		a := ApplySort(mk(identity), keys)
		b := ApplySort(mk(reversed), keys)
		pa, pb := parsedOnly(a), parsedOnly(b)
		if strings.Join(pa, ",") != strings.Join(pb, ",") {
			t.Fatalf("%s: order depends on input order: %v vs %v", dir, pa, pb)
		}
		exp := append([]string(nil), want...)
		if dir == "asc" {
			for i, j := 0, len(exp)-1; i < j; i, j = i+1, j-1 {
				exp[i], exp[j] = exp[j], exp[i]
			}
		}
		if strings.Join(pa, ",") != strings.Join(exp, ",") {
			t.Fatalf("%s: got %v, want %v", dir, pa, exp)
		}
		// Parseable rows first, then the rest in input order.
		for i, r := range a {
			parsed := ParseVersion(ScalarToString(r["v"])).OK
			if parsed != (i < len(want)) {
				t.Fatalf("%s: row %d (%v) is out of the parseable-first partition", dir, i, r["v"])
			}
		}
		var rest []int
		for _, r := range a[len(want):] {
			rest = append(rest, r["i"].(int))
		}
		for i := 1; i < len(rest); i++ {
			if rest[i] < rest[i-1] {
				t.Fatalf("%s: values that do not parse must keep input order, got %v", dir, rest)
			}
		}
	}
}

func TestPrereleaseCondition(t *testing.T) {
	c := ConditionSpec{Field: "_value", Op: "prerelease"}
	for in, want := range map[string]bool{"1.0.0-rc.1": true, "2.0.0b1": true, "1.0.0": false, "1.0.0-1": false, "nightly": false, "": false} {
		if got := evalConditionAny(c, nil, map[string]any{"_value": in}, nil, 0); got != want {
			t.Errorf("prerelease(%q) = %v, want %v", in, got, want)
		}
	}
	not := ConditionSpec{Field: "_value", Op: "prerelease", Not: true}
	if !evalConditionAny(not, nil, map[string]any{"_value": "1.0.0"}, nil, 0) {
		t.Error("not prerelease must hold for a stable version")
	}
	if err := ValidateConditionTree(ConditionSpec{Op: "prerelease", Value: "rc"}, true); err == nil {
		t.Error("prerelease with a value must not validate")
	}
}

func TestCollectionScalarRowsNewestStable(t *testing.T) {
	root := map[string]any{
		"latest":   "2.2.0rc1",
		"versions": []any{"1.26.4", "2.1.3", "2.1.10", "2.3.0-beta.1", true, nil, []any{"x"}, map[string]any{"_value": "0.1"}, json.Number("2")},
	}
	cols := map[string]CollectionPipelineSpec{
		"latestRow": {ArrayPath: "latest", ScalarRows: true},
		"stable": {
			ArrayPath:  "versions",
			ScalarRows: true,
			Concat:     []string{"latestRow"},
			Filter:     &FilterSpec{All: []ConditionSpec{{Field: "_value", Op: "prerelease", Not: true}}},
			Sort:       []SortKeySpec{{Field: "_value", Dir: "desc", Type: "version"}},
		},
	}
	if msg := ValidateCollections(cols); msg != "" {
		t.Fatal(msg)
	}
	latest := runCollectionPipeline(root, cols["latestRow"], nil, nil)
	if len(latest) != 1 || latest[0][EachScalarKey] != "2.2.0rc1" {
		t.Fatalf("a lone scalar is one row, got %v", latest)
	}
	work := map[string]any{"latest": root["latest"], "versions": root["versions"], "latestRow": []any{latest[0]}}
	rows := runCollectionPipeline(work, cols["stable"], nil, nil)
	var got []string
	for _, r := range rows {
		got = append(got, ScalarToString(r[EachScalarKey]))
	}
	// true is a scalar row ("true" does not parse and sorts last); null and the nested array are skipped;
	// the object element stays an object row; 2.2.0rc1 and 2.3.0-beta.1 are pre-releases.
	if strings.Join(got, ",") != "2.1.10,2.1.3,2,1.26.4,0.1,true" {
		t.Fatalf("got %v", got)
	}
	if msg := ValidateCollections(map[string]CollectionPipelineSpec{"x": {ScalarRows: true, Concat: []string{"y"}}, "y": {ArrayPath: "a"}}); msg != "collections.x.scalarRows requires arrayPath or arrayPaths" {
		t.Fatalf("scalarRows without a path: %q", msg)
	}
}

func TestPaginationTotalOnly(t *testing.T) {
	var doc Document
	n := 3
	applyPaginationMeta(&doc, &PaginationSpec{TotalVar: "n", TotalOnly: true}, map[string]any{}, 2, 2, nil, func(string) string { return "30" })
	if doc.Total == nil || *doc.Total != 30 || doc.Returned != nil || doc.Truncated != nil || doc.NextCursor != "" {
		t.Fatalf("totalOnly: got total=%v returned=%v truncated=%v cursor=%q", doc.Total, doc.Returned, doc.Truncated, doc.NextCursor)
	}
	doc = Document{}
	applyPaginationMeta(&doc, &PaginationSpec{DefaultTotal: &n, NextCursorPath: "next", TotalOnly: true}, map[string]any{"next": "abc"}, 1, 1, nil, nil)
	if doc.Total == nil || *doc.Total != 3 || doc.Returned != nil || doc.NextCursor != "abc" {
		t.Fatalf("totalOnly keeps nextCursorPath: %+v", doc)
	}
	if ValidatePagination(&PaginationSpec{TotalOnly: true}) == "" {
		t.Error("totalOnly needs a total source")
	}
}
