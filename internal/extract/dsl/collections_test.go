package dsl

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func decodeJSONForTest(t *testing.T, raw string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return out
}

// rowsJSON renders rows deterministically (encoding/json sorts map keys) for compact table assertions.
func rowsJSON(t *testing.T, rows []map[string]any) string {
	t.Helper()
	b, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCollectionSourcesPipeline(t *testing.T) {
	for _, tc := range []struct {
		name string
		root string
		cp   CollectionPipelineSpec
		want string
	}{
		{
			name: "legacy arrayPath keeps objects only",
			root: `{"items":[{"a":1},"skip",2,{"a":2}]}`,
			cp:   CollectionPipelineSpec{ArrayPath: "items"},
			want: `[{"a":1},{"a":2}]`,
		},
		{
			name: "arrayPaths: first candidate with an object row wins",
			root: `{"results":[],"items":["x"],"data":[{"id":"d1"}],"hits":[{"id":"h1"}]}`,
			cp:   CollectionPipelineSpec{ArrayPaths: []string{"missing", "results", "items", "data", "hits"}},
			want: `[{"id":"d1"}]`,
		},
		{
			name: "arrayPaths: nothing matches",
			root: `{"results":[]}`,
			cp:   CollectionPipelineSpec{ArrayPaths: []string{"results", "items"}},
			want: `null`,
		},
		{
			name: "asArray: lone object becomes one row",
			root: `{"License":{"callsign":"K1ABC"}}`,
			cp:   CollectionPipelineSpec{ArrayPath: "License", AsArray: true},
			want: `[{"callsign":"K1ABC"}]`,
		},
		{
			name: "asArray: array still wins and empty object is skipped",
			root: `{"a":{},"b":[{"n":1},{"n":2}]}`,
			cp:   CollectionPipelineSpec{ArrayPaths: []string{"a", "b"}, AsArray: true},
			want: `[{"n":1},{"n":2}]`,
		},
		{
			name: "without asArray an object is not a row",
			root: `{"License":{"callsign":"K1ABC"}}`,
			cp:   CollectionPipelineSpec{ArrayPath: "License"},
			want: `null`,
		},
		{
			name: "unnest array children carry parent fields (parent wins)",
			root: `{"series":[{"seriesID":"S1","catalog":{"t":"CPI"},"data":[{"year":"2024","seriesId":"child"},{"year":"2023"}]},{"seriesID":"S2","data":[]},{"seriesID":"S3"}]}`,
			cp: CollectionPipelineSpec{ArrayPath: "series", Unnest: []UnnestSpec{{
				ChildPath:    "data",
				ParentFields: map[string]string{"seriesId": "seriesID", "title": "catalog.t", "missing": "nope"},
			}}},
			want: `[{"seriesId":"S1","title":"CPI","year":"2024"},{"seriesId":"S1","title":"CPI","year":"2023"}]`,
		},
		{
			name: "unnest map of arrays injects the key in sorted order",
			root: `{"days":[{"site":"A","byDate":{"2024-02":[{"v":2}],"2024-01":[{"v":1},{"v":"1b"}],"meta":"x"}}]}`,
			cp:   CollectionPipelineSpec{ArrayPath: "days", Unnest: []UnnestSpec{{ChildPath: "byDate", KeyField: "date", ParentFields: map[string]string{"site": "site"}}}},
			want: `[{"date":"2024-01","site":"A","v":1},{"date":"2024-01","site":"A","v":"1b"},{"date":"2024-02","site":"A","v":2}]`,
		},
		{
			name: "unnest child object becomes one row; two stages",
			root: `{"response":{"modules":[{"results":[{"data":{"name":"A"}},{"noData":true},{"data":{}}]},{"results":[{"data":{"name":"B"}}]}]}}`,
			cp:   CollectionPipelineSpec{ArrayPath: "response.modules", Unnest: []UnnestSpec{{ChildPath: "results"}, {ChildPath: "data"}}},
			want: `[{"name":"A"},{"name":"B"}]`,
		},
		{
			name: "unnest does not mutate the source rows",
			root: `{"g":[{"tty":"BN","p":[{"rxcui":"1"}]}]}`,
			cp:   CollectionPipelineSpec{ArrayPath: "g", Unnest: []UnnestSpec{{ChildPath: "p", ParentFields: map[string]string{"groupTty": "tty"}}}},
			want: `[{"groupTty":"BN","rxcui":"1"}]`,
		},
		{
			name: "fixed order: unnest -> concat -> filter -> sort -> limit",
			root: `{"other":[{"n":5,"keep":true}],"g":[{"c":[{"n":3,"keep":true},{"n":1,"keep":false},{"n":2,"keep":true}]}]}`,
			cp: CollectionPipelineSpec{
				ArrayPath: "g",
				Unnest:    []UnnestSpec{{ChildPath: "c"}},
				Concat:    []string{"other"},
				Filter:    &FilterSpec{All: []ConditionSpec{{Field: "keep", Op: "truthy"}}},
				Sort:      []SortKeySpec{{Field: "n", Type: "num", Dir: "desc"}},
				Limit:     2,
			},
			want: `[{"keep":true,"n":5},{"keep":true,"n":3}]`,
		},
		{
			name: "concat only",
			root: `{"a":[{"x":1}],"b":[{"x":2},"s"]}`,
			cp:   CollectionPipelineSpec{Concat: []string{"a", "b"}},
			want: `[{"x":1},{"x":2}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := decodeJSONForTest(t, tc.root)
			before := rowsJSON(t, []map[string]any{root})
			got := runCollectionPipeline(root, tc.cp, nil, func(string) string { return "" })
			if g := rowsJSON(t, got); g != tc.want {
				t.Errorf("rows = %s\nwant   %s", g, tc.want)
			}
			if after := rowsJSON(t, []map[string]any{root}); after != before {
				t.Errorf("pipeline mutated its input:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

func TestCollectionSourcesCaps(t *testing.T) {
	parents := make([]any, 3)
	for i := range parents {
		kids := make([]any, MaxCollectionItems)
		for j := range kids {
			kids[j] = map[string]any{"j": j}
		}
		parents[i] = map[string]any{"kids": kids}
	}
	root := map[string]any{"p": parents, "q": parents}
	rows := runCollectionPipeline(root, CollectionPipelineSpec{ArrayPath: "p", Unnest: []UnnestSpec{{ChildPath: "kids"}}}, nil, nil)
	if len(rows) != MaxCollectionItems {
		t.Fatalf("unnest rows = %d, want cap %d", len(rows), MaxCollectionItems)
	}
	root["flat"] = func() []any {
		out := make([]any, len(rows))
		for i, r := range rows {
			out[i] = r
		}
		return out
	}()
	rows = runCollectionPipeline(root, CollectionPipelineSpec{ArrayPath: "flat", Concat: []string{"flat", "flat"}}, nil, nil)
	if len(rows) != MaxCollectionItems {
		t.Fatalf("concat rows = %d, want cap %d", len(rows), MaxCollectionItems)
	}
	many := make([]string, MaxCollectionArrayPaths+3)
	for i := range many {
		many[i] = fmt.Sprintf("m%d", i)
	}
	many[len(many)-1] = "p"
	if got := collectionSourceRows(root, CollectionPipelineSpec{ArrayPaths: many}); got != nil {
		t.Errorf("arrayPaths beyond the cap must not be read, got %d rows", len(got))
	}
}

func TestCollectionEvalOrder(t *testing.T) {
	cols := map[string]CollectionPipelineSpec{
		"a":   {ArrayPaths: []string{"z.rows", "raw"}},
		"b":   {Concat: []string{"a", "c"}},
		"c":   {ArrayPath: "src"},
		"z":   {ArrayPath: "src"},
		"ind": {ArrayPath: "k"},
	}
	want := []string{"z", "a", "c", "b", "ind"}
	for i := 0; i < 20; i++ {
		if got := collectionEvalOrder(cols); !reflect.DeepEqual(got, want) {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	if got := CollectionDependencies("b", cols); !reflect.DeepEqual(got, []string{"a", "c"}) {
		t.Errorf("deps(b) = %v", got)
	}
	// A cycle (rejected at compile time) still evaluates every collection exactly once.
	cyc := map[string]CollectionPipelineSpec{"x": {Concat: []string{"y"}, ArrayPath: "s"}, "y": {Concat: []string{"x"}, ArrayPath: "s"}}
	if got := collectionEvalOrder(cyc); len(got) != 2 {
		t.Errorf("cycle order = %v", got)
	}
}

type sharedCollectionCases struct {
	Collections []struct {
		Name        string                            `json:"name"`
		Collections map[string]CollectionPipelineSpec `json:"collections"`
		Want        string                            `json:"want"`
	} `json:"collections"`
	Sections []struct {
		Name    string      `json:"name"`
		Section SectionSpec `json:"section"`
		Want    string      `json:"want"`
	} `json:"sections"`
}

// TestValidateCollectionsSharedCases runs the case table that hub/test/adapter-dsl-collection-sources.test.ts
// also runs against validateCollectionsV2 / validateSectionEmptyRecordV2, so Go and the compiler agree word for word.
func TestValidateCollectionsSharedCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "collection_validation_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases sharedCollectionCases
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases.Collections) < 10 || len(cases.Sections) < 4 {
		t.Fatalf("case table too small: %d / %d", len(cases.Collections), len(cases.Sections))
	}
	for _, c := range cases.Collections {
		if got := ValidateCollections(c.Collections); got != c.Want {
			t.Errorf("%s: ValidateCollections = %q, want %q", c.Name, got, c.Want)
		}
	}
	for _, c := range cases.Sections {
		if got := ValidateSectionEmptyRecord(c.Section); got != c.Want {
			t.Errorf("%s: ValidateSectionEmptyRecord = %q, want %q", c.Name, got, c.Want)
		}
	}
}

func TestCollectionSourcesExecute(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json", JSON: &JSONSourceSpec{WrapRootArrayAs: "rootRows"}},
		Collections: map[string]CollectionPipelineSpec{
			"groupRows": {ArrayPath: "drugGroup.conceptGroup", Unnest: []UnnestSpec{{ChildPath: "conceptProperties", ParentFields: map[string]string{"groupTty": "tty"}}}},
			"rows":      {ArrayPaths: []string{"rootRows", "groupRows"}},
		},
		Vars: map[string]VarSpec{
			"q":     {QueryParams: []string{"name"}},
			"count": {Steps: []StepSpec{{Op: "count", Path: "rows"}}},
		},
		Emit: EmitSpec{
			TitleTemplate: "Drugs: {q}",
			Bullets:       []BulletSpec{{Label: "Concepts", Template: "{count}"}},
			Sections: []SectionSpec{{
				Heading:   "Concepts",
				ArrayPath: "rows",
				ItemVars: map[string]VarSpec{
					"rxcui": {Paths: []string{"rxcui"}},
					"tty":   {Paths: []string{"tty", "groupTty"}},
				},
				Columns:           []TableColumnSpec{{Header: "RxCUI", Template: "{rxcui}"}, {Header: "TTY", Template: "{tty}"}},
				RecordFields:      map[string]string{"rxcui": "{rxcui}", "tty": "{tty}"},
				EmptyRecordFields: map[string]string{"status": "no concepts", "query": "{q}", "blank": "{nothing}"},
			}},
			Pagination: &PaginationSpec{TotalFromCollection: true, OmitFalseTruncated: true},
		},
	}
	run := func(body string) *Document {
		t.Helper()
		doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/REST/drugs.json?name=demo", Params: map[string]string{}}, ExecuteOptions{})
		if !ok {
			t.Fatalf("Execute(%s) failed", body)
		}
		return doc
	}

	doc := run(`{"drugGroup":{"conceptGroup":[{"tty":"BN","conceptProperties":[{"rxcui":"11"},{"rxcui":"12","tty":"SBD"}]},{"tty":"IN"}]}}`)
	for _, want := range []string{"# Drugs: demo", "- **Concepts**: 2", "| 11 | BN |", "| 12 | SBD |"} {
		if !strings.Contains(doc.Markdown, want) {
			t.Errorf("markdown missing %q:\n%s", want, doc.Markdown)
		}
	}
	if g := rowsJSON(t, doc.Records); g != `[{"rxcui":"11","tty":"BN"},{"rxcui":"12","tty":"SBD"}]` {
		t.Errorf("records = %s", g)
	}

	doc = run(`[{"rxcui":"99","tty":"IN"}]`)
	if !strings.Contains(doc.Markdown, "| 99 | IN |") {
		t.Errorf("root-array rows not used:\n%s", doc.Markdown)
	}

	// No rows anywhere: exactly one fallback record from top-level vars; blank fields are dropped.
	doc = run(`{"drugGroup":{"conceptGroup":[{"tty":"BN"}]}}`)
	if g := rowsJSON(t, doc.Records); g != `[{"query":"demo","status":"no concepts"}]` {
		t.Errorf("empty-record = %s", g)
	}
	if doc.Returned == nil || *doc.Returned != 1 {
		t.Errorf("returned = %v, want 1 (the fallback record)", doc.Returned)
	}
}

func TestEmptyRecordFieldsNotEmittedWhenSectionSkipped(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars:   map[string]VarSpec{"flag": {Paths: []string{"flag"}}},
		Emit: EmitSpec{
			TitleTemplate: "T",
			Sections: []SectionSpec{
				{WhenVar: "flag", ArrayPath: "rows", Columns: []TableColumnSpec{{Header: "A", Paths: []string{"a"}}}, EmptyRecordFields: map[string]string{"status": "empty"}},
				{ArrayPath: "rows2", Columns: []TableColumnSpec{{Header: "A", Paths: []string{"a"}}}, RecordFields: map[string]string{"a": "{a}"}, EmptyRecordFields: map[string]string{"status": "empty2"}},
			},
		},
	}
	// Section 1 is switched off by whenVar: no fallback record even though its rows are empty.
	doc, ok := Execute(spec, Input{Body: `{"flag":"","rows":[],"rows2":[{"a":"x"}]}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok {
		t.Fatal("Execute failed")
	}
	if g := rowsJSON(t, doc.Records); g != `[{"a":"x"}]` {
		t.Errorf("skipped section: records = %s", g)
	}
	// Section 1 runs with no rows (fallback record), section 2 has a row (no fallback).
	doc, ok = Execute(spec, Input{Body: `{"flag":"yes","rows":[],"rows2":[{"a":"x"}]}`, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok {
		t.Fatal("Execute failed")
	}
	if g := rowsJSON(t, doc.Records); g != `[{"status":"empty"},{"a":"x"}]` {
		t.Errorf("records = %s", g)
	}
}
