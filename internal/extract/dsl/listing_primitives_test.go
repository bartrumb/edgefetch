package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

// listingSpec is a job-listing spec over `rows`: a required title, a table and records.
func listingSpec(rows CollectionPipelineSpec, sec SectionSpec, pag *PaginationSpec) Spec {
	sec.ArrayPath = "rows"
	if sec.RequireItemVar == "" {
		sec.RequireItemVar = "t"
	}
	sec.ItemVars = map[string]VarSpec{"t": {Paths: []string{"title"}, CaseInsensitive: true}}
	sec.Columns = []TableColumnSpec{{Header: "Role", Template: "{t}"}}
	sec.RecordFields = map[string]string{"title": "{t}"}
	return Spec{
		DSL:         Version2,
		Source:      SourceSpec{Kind: "json"},
		Collections: map[string]CollectionPipelineSpec{"rows": rows},
		Emit: EmitSpec{
			TitleTemplate: "Jobs",
			MetaLine:      []BulletSpec{{Template: "Showing {_returned} of {_total}."}},
			Sections:      []SectionSpec{sec},
			Pagination:    pag,
		},
	}
}

func runListing(t *testing.T, spec Spec, body string) *Document {
	t.Helper()
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/jobs"}, ExecuteOptions{})
	if !ok {
		t.Fatalf("expected a document for %s", body)
	}
	return doc
}

func TestConditionCaseInsensitiveField(t *testing.T) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(`{"Error":"boom","status":"ok","Nested":{"Code":500}}`), &obj); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		cond ConditionSpec
		want bool
	}{
		{ConditionSpec{Field: "error", Op: "exists"}, false},
		{ConditionSpec{Field: "error", Op: "exists", CaseInsensitive: true}, true},
		{ConditionSpec{Field: "nested.code", Op: "gte", Num: listingNum(400), CaseInsensitive: true}, true},
		// The exact key wins: `status` is present, so the fold pass never runs.
		{ConditionSpec{Field: "status", Op: "equals", Value: "ok", CaseInsensitive: true}, true},
		{ConditionSpec{Field: "missing", Op: "exists", CaseInsensitive: true}, false},
		{ConditionSpec{Field: "error", Op: "exists", CaseInsensitive: true, Not: true}, false},
	}
	for i, tc := range cases {
		if err := ValidateConditionTree(tc.cond, false); err != nil {
			t.Fatalf("case %d invalid: %v", i, err)
		}
		if got := EvalCondition(tc.cond, nil, obj, nil); got != tc.want {
			t.Fatalf("case %d (%+v): got %v, want %v", i, tc.cond, got, tc.want)
		}
	}
	if err := ValidateConditionTree(ConditionSpec{Var: "x", Op: "exists", CaseInsensitive: true}, true); err == nil || !strings.Contains(err.Error(), ConditionCaseInsensitiveErr) {
		t.Fatalf("caseInsensitive without field: %v", err)
	}
	grp := ConditionSpec{CaseInsensitive: true, All: []ConditionSpec{{Field: "a", Op: "exists"}}}
	if err := ValidateConditionTree(grp, false); err == nil {
		t.Fatal("a group cannot set caseInsensitive")
	}
}

func TestLimitAfterRequire(t *testing.T) {
	// Rows 1, 3 and 5 have no title. Without the option `limit` slices raw rows first.
	body := `{"jobs":[{"title":"A"},{},{"title":"B"},{},{"title":"C"},{"title":"D"}]}`
	rows := CollectionPipelineSpec{ArrayPath: "jobs"}
	pag := &PaginationSpec{TotalFromCollection: true}

	doc := runListing(t, listingSpec(rows, SectionSpec{Limit: 3}, pag), body)
	if len(doc.Records) != 2 || *doc.Total != 6 {
		t.Fatalf("raw-row limit: %d records, total %d", len(doc.Records), *doc.Total)
	}

	doc = runListing(t, listingSpec(rows, SectionSpec{Limit: 3, LimitAfterRequire: true}, pag), body)
	if len(doc.Records) != 3 || doc.Records[2]["title"] != "C" {
		t.Fatalf("limitAfterRequire keeps the first 3 valid rows: %+v", doc.Records)
	}
	if *doc.Total != 4 || *doc.Returned != 3 || !*doc.Truncated {
		t.Fatalf("pre-limit count is the valid rows: total %d returned %d truncated %v", *doc.Total, *doc.Returned, *doc.Truncated)
	}
	if !strings.Contains(doc.Markdown, "Showing 3 of 4.") {
		t.Fatalf("metaLine placeholders: %q", doc.Markdown)
	}

	for _, bad := range []SectionSpec{
		{LimitAfterRequire: true, Columns: []TableColumnSpec{{Header: "A"}}},
		{LimitAfterRequire: true, RequireItemVar: "t"},
		{LimitAfterRequire: true, RequireItemVar: "t", Columns: []TableColumnSpec{{Header: "A"}}, RecordLimit: 2},
		{LimitAfterRequire: true, RequireItemVar: "t", Columns: []TableColumnSpec{{Header: "A"}}, GroupBy: &GroupBySpec{Field: "x"}},
	} {
		if msg := ValidateLimitAfterRequire(bad); !strings.Contains(msg, LimitAfterRequireErr) {
			t.Fatalf("%+v: got %q", bad, msg)
		}
	}
	if msg := ValidateLimitAfterRequire(SectionSpec{LimitAfterRequire: true, RequireItemVar: "t", Columns: []TableColumnSpec{{Header: "A"}}}); msg != "" {
		t.Fatalf("valid section rejected: %q", msg)
	}
}

func TestPaginationPageSize(t *testing.T) {
	rows := CollectionPipelineSpec{ArrayPath: "jobs"}
	spec := listingSpec(rows, SectionSpec{}, &PaginationSpec{TotalVar: "n", TotalFromCollection: true, PageSize: 3})
	spec.Vars = map[string]VarSpec{"n": {Paths: []string{"total"}}}
	cases := []struct {
		body      string
		truncated bool
	}{
		// total 3 > returned 2, but one page holds 3: not truncated.
		{`{"total":3,"jobs":[{"title":"A"},{"title":"B"}]}`, false},
		{`{"total":4,"jobs":[{"title":"A"},{"title":"B"}]}`, true},
		{`{"jobs":[{"title":"A"},{"title":"B"},{"title":"C"},{"title":"D"}]}`, true},
	}
	for _, tc := range cases {
		doc := runListing(t, spec, tc.body)
		if doc.Truncated == nil || *doc.Truncated != tc.truncated {
			t.Fatalf("%s: truncated %v, want %v", tc.body, doc.Truncated, tc.truncated)
		}
	}
	// truncatedVar still forces truncation.
	spec.Vars["next"] = VarSpec{Paths: []string{"next"}}
	spec.Emit.Pagination.TruncatedVar = "next"
	doc := runListing(t, spec, `{"total":2,"next":"p2","jobs":[{"title":"A"},{"title":"B"}]}`)
	if doc.Truncated == nil || !*doc.Truncated {
		t.Fatalf("truncatedVar with pageSize: %+v", doc.Truncated)
	}

	for _, bad := range []PaginationSpec{{PageSize: -1}, {PageSize: MaxCollectionItems + 1}} {
		if msg := ValidatePageSize(&bad); !strings.Contains(msg, PageSizeErrRange) {
			t.Fatalf("%+v: got %q", bad, msg)
		}
	}
	for _, bad := range []PaginationSpec{{PageSize: 25, OmitTruncated: true}, {PageSize: 25, TotalOnly: true, TotalVar: "n"}} {
		if msg := ValidatePagination(&bad); !strings.Contains(msg, PageSizeErrCombo) {
			t.Fatalf("%+v: got %q", bad, msg)
		}
	}
}

func TestFindArray(t *testing.T) {
	fa := &FindArraySpec{
		Keys:     []string{"jobs", "results", "data"},
		Descend:  []string{"props", "pageProps", "data"},
		ItemKeys: []string{"title", "name"},
	}
	cases := []struct {
		name, body string
		fold       bool
		want       []string
	}{
		{"top-level key", `{"jobs":[{"title":"A"},{"title":"B"}]}`, false, []string{"A", "B"}},
		{"keys are tried in order", `{"results":[{"title":"R"}],"jobs":[{"title":"J"}]}`, false, []string{"J"}},
		{"an array without row-like objects is skipped", `{"jobs":[{"id":1}],"results":[{"name":"N"}]}`, false, []string{"N"}},
		{"objects under keys are searched", `{"data":{"results":[{"title":"D"}]}}`, false, []string{"D"}},
		{"descend keys", `{"props":{"pageProps":{"jobs":[{"title":"P"}]}}}`, false, []string{"P"}},
		{"item keys fold only with caseInsensitive", `{"jobs":[{"Title":"F"}]}`, false, nil},
		{"item keys fold", `{"jobs":[{"Title":"F"}]}`, true, []string{"F"}},
		{"non-object elements are dropped", `{"jobs":["x",{"title":"A"},3]}`, false, []string{"A"}},
		{"no match", `{"other":[{"title":"A"}]}`, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var root any
			if err := json.Unmarshal([]byte(tc.body), &root); err != nil {
				t.Fatal(err)
			}
			rows := findArrayRows(root, fa, tc.fold)
			var got []string
			for _, r := range rows {
				v, _ := r["title"].(string)
				if v == "" {
					v, _ = r["Title"].(string)
				}
				if v == "" {
					v, _ = r["name"].(string)
				}
				got = append(got, v)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}

	// Depth: a row array nested deeper than maxDepth is not found.
	deep := `{"data":{"data":{"data":{"jobs":[{"title":"deep"}]}}}}`
	var root any
	_ = json.Unmarshal([]byte(deep), &root)
	if rows := findArrayRows(root, &FindArraySpec{Keys: []string{"data", "jobs"}, ItemKeys: []string{"title"}, MaxDepth: 2}, false); rows != nil {
		t.Fatalf("maxDepth 2 must stop the walk, got %v", rows)
	}
	if rows := findArrayRows(root, &FindArraySpec{Keys: []string{"data", "jobs"}, ItemKeys: []string{"title"}}, false); len(rows) != 1 {
		t.Fatalf("default depth finds it, got %v", rows)
	}

	// End to end through a collection.
	spec := listingSpec(CollectionPipelineSpec{FindArray: fa, CaseInsensitive: true}, SectionSpec{}, &PaginationSpec{TotalFromCollection: true})
	doc := runListing(t, spec, `{"props":{"pageProps":{"data":{"results":[{"TITLE":"X"},{"title":"Y"}]}}}}`)
	if len(doc.Records) != 2 || doc.Records[0]["title"] != "X" {
		t.Fatalf("records %+v", doc.Records)
	}
}

func TestValidateFindArray(t *testing.T) {
	ok := FindArraySpec{Keys: []string{"jobs"}, ItemKeys: []string{"title"}}
	tooMany := make([]string, MaxFindArrayKeys+1)
	for i := range tooMany {
		tooMany[i] = "k"
	}
	cases := []struct {
		cp   CollectionPipelineSpec
		want string
	}{
		{CollectionPipelineSpec{FindArray: &ok}, ""},
		{CollectionPipelineSpec{FindArray: &FindArraySpec{ItemKeys: []string{"t"}}}, FindArrayErrKeys},
		{CollectionPipelineSpec{FindArray: &FindArraySpec{Keys: []string{"j"}}}, FindArrayErrKeys},
		{CollectionPipelineSpec{FindArray: &FindArraySpec{Keys: tooMany, ItemKeys: []string{"t"}}}, FindArrayErrTooMany},
		{CollectionPipelineSpec{FindArray: &FindArraySpec{Keys: []string{"a.b"}, ItemKeys: []string{"t"}}}, FindArrayErrKey},
		{CollectionPipelineSpec{FindArray: &FindArraySpec{Keys: []string{"a"}, Descend: []string{" "}, ItemKeys: []string{"t"}}}, FindArrayErrKey},
		{CollectionPipelineSpec{FindArray: &FindArraySpec{Keys: []string{"a"}, ItemKeys: []string{"t"}, MaxDepth: 9}}, FindArrayErrDepth},
		{CollectionPipelineSpec{FindArray: &ok, ArrayPath: "jobs"}, FindArrayErrSource},
		{CollectionPipelineSpec{FindArray: &ok, ScalarRows: true}, FindArrayErrSource},
	}
	for i, tc := range cases {
		got := ValidateFindArray("rows", tc.cp)
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Fatalf("case %d: got %q, want %q", i, got, tc.want)
		}
	}
}

func FuzzFindArray(f *testing.F) {
	for _, s := range []string{`{"jobs":[{"title":"A"}]}`, `[{"title":"x"}]`, `{"data":{"data":{"data":{}}}}`, `{"props":{"pageProps":{"jobs":[1,2,{"name":"n"}]}}}`} {
		f.Add(s)
	}
	fa := &FindArraySpec{Keys: []string{"jobs", "data", "results"}, Descend: []string{"props", "pageProps", "data"}, ItemKeys: []string{"title", "name"}}
	f.Fuzz(func(t *testing.T, body string) {
		var root any
		if json.Unmarshal([]byte(body), &root) != nil {
			return
		}
		for _, fold := range []bool{false, true} {
			rows := findArrayRows(root, fa, fold)
			if len(rows) > MaxCollectionItems {
				t.Fatalf("%d rows over the collection cap", len(rows))
			}
			if rows != nil && !findArrayQualifies(anyRows(rows), fa.ItemKeys, fold) {
				t.Fatal("returned rows must qualify")
			}
		}
	})
}

func listingNum(f float64) *float64 { return &f }

func anyRows(rows []map[string]any) []any {
	out := make([]any, len(rows))
	for i, r := range rows {
		out[i] = r
	}
	return out
}

func TestSectionLimitVar(t *testing.T) {
	// Shared 5-row budget across Components (table with limitAfterRequire) and Incidents (bullet list):
	// comps gets min(len(validComps), max(5 - min(len(incs), 3), 2)), and incs gets 5 - shownComps.
	buildSpec := func(compLimVar, incLimVar string) Spec {
		return Spec{
			DSL:    Version2,
			Source: SourceSpec{Kind: "json"},
			Vars: map[string]VarSpec{
				compLimVar: {Paths: []string{"compCap"}},
				incLimVar:  {Paths: []string{"incCap"}},
			},
			Emit: EmitSpec{
				TitleTemplate: "Status",
				Sections: []SectionSpec{
					{
						Heading:           "Components",
						ArrayPath:         "components",
						ItemVars:          map[string]VarSpec{"n": {Paths: []string{"name"}}},
						RequireItemVar:    "n",
						LimitVar:          compLimVar,
						LimitAfterRequire: true,
						FailIfEmptyRows:   true,
						Columns:           []TableColumnSpec{{Header: "Component", Template: "{n}"}},
						RecordFields:      map[string]string{"type": "component", "name": "{n}"},
					},
					{
						Heading:      "Incidents",
						ArrayPath:    "incidents",
						ItemVars:     map[string]VarSpec{"n": {Paths: []string{"name"}}},
						LimitVar:     incLimVar,
						ItemTemplate: "- {n}",
						RecordFields: map[string]string{"type": "incident", "name": "{n}"},
					},
				},
				Pagination: &PaginationSpec{TotalFromCollection: true},
			},
		}
	}

	spec := buildSpec("compCap", "incCap")

	// 1. Positive budgets split across both sections; invalid empty-name component is skipped by limitAfterRequire.
	doc := runListing(t, spec, `{"compCap":2,"incCap":2,"components":[{"name":"API"},{"name":""},{"name":"DB"},{"name":"CDN"}],"incidents":[{"name":"Inc1"},{"name":"Inc2"},{"name":"Inc3"}]}`)
	if len(doc.Records) != 4 || *doc.Total != 6 || *doc.Returned != 4 || !*doc.Truncated {
		t.Fatalf("split budget mismatch: recs=%d total=%d returned=%d trunc=%v", len(doc.Records), *doc.Total, *doc.Returned, *doc.Truncated)
	}
	if !strings.Contains(doc.Markdown, "## Components") || !strings.Contains(doc.Markdown, "## Incidents") {
		t.Fatalf("expected both sections: %s", doc.Markdown)
	}

	// 2. Zero / negative / blank limitVar skips rendering that section (even with FailIfEmptyRows: true!) while keeping pre-limit total.
	docZeroComp := runListing(t, spec, `{"compCap":0,"incCap":2,"components":[{"name":"API"},{"name":""},{"name":"DB"}],"incidents":[{"name":"Inc1"}]}`)
	if len(docZeroComp.Records) != 1 || *docZeroComp.Total != 3 || *docZeroComp.Returned != 1 {
		t.Fatalf("zero compCap with limitAfterRequire: recs=%d total=%d returned=%d", len(docZeroComp.Records), *docZeroComp.Total, *docZeroComp.Returned)
	}
	if strings.Contains(docZeroComp.Markdown, "## Components") || !strings.Contains(docZeroComp.Markdown, "## Incidents") {
		t.Fatalf("expected Components omitted when compCap=0: %s", docZeroComp.Markdown)
	}

	// 3. Huge / float / negative parse bounds (32-bit safe).
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"", 0},
		{"  ", 0},
		{"abc", 0},
		{"-7", 0},
		{"0", 0},
		{"0.9", 0},
		{"3.9", 3},
		{"25", 25},
		{"500", 500},
		{"999999", 500},
		{"1e100", 500},
		{"-1e100", 0},
	} {
		if got := parseSectionLimitVar(tc.in); got != tc.want {
			t.Fatalf("parseSectionLimitVar(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}

	// 4. Property: for every nA in 0..12, nB in 0..12, and budget B in 1..15, shared budget never emits > B records and Total == nA + nB.
	propSpec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"budget":  {Paths: []string{"budget"}},
			"lenA":    {LenOf: "a"},
			"shownA":  {Paths: []string{"budget"}, Steps: []StepSpec{{Op: "math", Fn: "min", Args: []string{".", "{lenA}"}}}},
			"remForB": {Paths: []string{"budget"}, Steps: []StepSpec{{Op: "math", Fn: "sub", Args: []string{".", "{shownA}"}}}},
		},
		Emit: EmitSpec{
			TitleTemplate: "Prop",
			Sections: []SectionSpec{
				{Heading: "A", ArrayPath: "a", LimitVar: "budget", Columns: []TableColumnSpec{{Header: "V", Paths: []string{"v"}}}, RecordFields: map[string]string{"v": "{v}"}},
				{Heading: "B", ArrayPath: "b", LimitVar: "remForB", ItemTemplate: "- {v}", RecordFields: map[string]string{"v": "{v}"}},
			},
			Pagination: &PaginationSpec{TotalFromCollection: true},
		},
	}
	for b := 1; b <= 15; b += 3 {
		for nA := 0; nA <= 12; nA += 3 {
			for nB := 0; nB <= 12; nB += 3 {
				if nA == 0 && nB == 0 {
					continue
				}
				makeArr := func(n int) []map[string]any {
					arr := make([]map[string]any, n)
					for i := 0; i < n; i++ {
						arr[i] = map[string]any{"v": "x"}
					}
					return arr
				}
				raw, _ := json.Marshal(map[string]any{"budget": b, "a": makeArr(nA), "b": makeArr(nB)})
				d := runListing(t, propSpec, string(raw))
				wantRet := nA + nB
				if wantRet > b {
					wantRet = b
				}
				if len(d.Records) != wantRet || *d.Total != nA+nB || *d.Returned != wantRet {
					t.Fatalf("b=%d nA=%d nB=%d: got recs=%d total=%d ret=%d", b, nA, nB, len(d.Records), *d.Total, *d.Returned)
				}
			}
		}
	}

	// 5. Validation cases.
	for _, bad := range []struct {
		sec  SectionSpec
		want string
	}{
		{SectionSpec{LimitVar: "1bad", Columns: []TableColumnSpec{{Header: "A"}}}, LimitVarErrName},
		{SectionSpec{LimitVar: "a.b", Columns: []TableColumnSpec{{Header: "A"}}}, LimitVarErrName},
		{SectionSpec{LimitVar: strings.Repeat("x", 65), Columns: []TableColumnSpec{{Header: "A"}}}, LimitVarErrName},
		{SectionSpec{LimitVar: "cap", Limit: 10, Columns: []TableColumnSpec{{Header: "A"}}}, LimitVarErrCombo},
		{SectionSpec{LimitVar: "cap", TextVar: "body"}, LimitVarErrCombo},
		{SectionSpec{LimitVar: "cap", KVTable: &KVTableSpec{IncludeRest: true}}, LimitVarErrCombo},
		{SectionSpec{LimitVar: "cap", TreeComments: &TreeCommentsSpec{ChildrenPath: "c", AuthorPath: "a", HTMLTextPath: "t"}}, LimitVarErrCombo},
	} {
		if msg := ValidateLimitVar(bad.sec); !strings.Contains(msg, bad.want) {
			t.Fatalf("%+v: got %q, want %q", bad.sec, msg, bad.want)
		}
	}
	if msg := ValidateLimitVar(SectionSpec{LimitVar: "cap_1", Columns: []TableColumnSpec{{Header: "A"}}}); msg != "" {
		t.Fatalf("valid limitVar rejected: %q", msg)
	}
}

func FuzzSectionLimitVar(f *testing.F) {
	for _, s := range []string{"0", "1", "25", "500", "9999", "-5", "3.7", "1e50", "NaN", "Inf", "", "  12  "} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, rawLim string) {
		n := parseSectionLimitVar(rawLim)
		if n < 0 || n > 500 {
			t.Fatalf("parseSectionLimitVar(%q) = %d outside 0..500", rawLim, n)
		}
		spec := Spec{
			DSL:    Version2,
			Source: SourceSpec{Kind: "json"},
			Vars:   map[string]VarSpec{"cap": {Literal: rawLim}},
			Emit: EmitSpec{
				TitleTemplate:  "Fuzz",
				DescriptionVar: "cap",
				Sections: []SectionSpec{
					{
						Heading:           "Items",
						ArrayPath:         "items",
						ItemVars:          map[string]VarSpec{"t": {Paths: []string{"t"}}},
						RequireItemVar:    "t",
						LimitVar:          "cap",
						LimitAfterRequire: true,
						Columns:           []TableColumnSpec{{Header: "T", Template: "{t}"}},
						RecordFields:      map[string]string{"t": "{t}"},
					},
				},
			},
		}
		doc, ok := Execute(spec, Input{Body: `{"items":[{"t":"a"},{},{"t":"b"},{"t":"c"}]}`, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatalf("expected document for rawLim=%q", rawLim)
		}
		evalN := parseSectionLimitVar(doc.Description)
		want := 3
		if evalN < want {
			want = evalN
		}
		if len(doc.Records) != want {
			t.Fatalf("rawLim=%q (desc=%q evalN=%d): got %d records, want %d", rawLim, doc.Description, evalN, len(doc.Records), want)
		}
	})
}
