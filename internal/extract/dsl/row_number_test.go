package dsl

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

// trackSpec numbers the kept rows of an unnested `sets[].song[]` track listing (the setlist shape).
func trackSpec(sec SectionSpec) Spec {
	sec.ArrayPath = "songs"
	sec.RequireItemVar = "t"
	sec.ItemVars = map[string]VarSpec{
		"t":   {Paths: []string{"name"}, PathTypes: []string{"string"}, Steps: []StepSpec{{Op: "plainField", MaxChars: 80}}},
		"set": {Paths: []string{"setName"}, Default: "Main Set"},
	}
	return Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Collections: map[string]CollectionPipelineSpec{
			"songs": {ArrayPath: "sets", Unnest: []UnnestSpec{{ChildPath: "song", ParentFields: map[string]string{"setName": "name"}}}},
		},
		Emit: EmitSpec{TitleTemplate: "Setlist", Sections: []SectionSpec{sec}},
	}
}

const trackBody = `{"sets":[{"name":"Main","song":[{"name":"A"},{"name":""},{"name":"B"}]},{"song":[{},{"name":"C"},{"name":"D"}]}]}`

func TestRowNumberVarCountsKeptRows(t *testing.T) {
	sec := SectionSpec{
		RowNumberVar: "n",
		Columns:      []TableColumnSpec{{Header: "#", Template: "{n}"}, {Header: "Set", Template: "{set}"}, {Header: "Song", Template: "{t}"}},
		RecordFields: map[string]string{"position": "{n}", "source": "{index1}", "title": "{t}"},
	}
	doc := runListing(t, trackSpec(sec), trackBody)
	want := "| 1 | Main | A |\n| 2 | Main | B |\n| 3 | Main Set | C |\n| 4 | Main Set | D |"
	if !strings.Contains(doc.Markdown, want) {
		t.Fatalf("kept rows are numbered 1..4:\n%s", doc.Markdown)
	}
	// index1 stays the source position: B is row 3 of the unnested rows, C row 5.
	if doc.Records[1]["position"] != "2" || doc.Records[1]["source"] != "3" || doc.Records[2]["source"] != "5" {
		t.Fatalf("records: %+v", doc.Records)
	}

	// With limitAfterRequire the ordinal stops at the limit.
	sec.Limit, sec.LimitAfterRequire = 3, true
	doc = runListing(t, trackSpec(sec), trackBody)
	if !strings.Contains(doc.Markdown, "| 3 | Main Set | C |") || strings.Contains(doc.Markdown, "| D |") || len(doc.Records) != 3 {
		t.Fatalf("limitAfterRequire caps the numbered rows:\n%s", doc.Markdown)
	}
}

func TestRowNumberVarTemplates(t *testing.T) {
	doc := runListing(t, trackSpec(SectionSpec{RowNumberVar: "rank", ItemTemplate: "{rank}. {t}"}), trackBody)
	if !strings.Contains(doc.Markdown, "- 1. A\n- 2. B\n- 3. C\n- 4. D") {
		t.Fatalf("itemTemplate:\n%s", doc.Markdown)
	}
	doc = runListing(t, trackSpec(SectionSpec{RowNumberVar: "pos", ItemBlockTemplate: "Track {pos}: {t}"}), trackBody)
	if !strings.Contains(doc.Markdown, "Track 1: A\n\nTrack 2: B\n\nTrack 3: C\n\nTrack 4: D") {
		t.Fatalf("itemBlockTemplate:\n%s", doc.Markdown)
	}
	// Ordinals run across groups.
	grouped := SectionSpec{RowNumberVar: "n", ItemTemplate: "{n} {t}", GroupBy: &GroupBySpec{Field: "setName"}}
	doc = runListing(t, trackSpec(grouped), trackBody)
	for i, s := range []string{"A", "B", "C", "D"} {
		if !strings.Contains(doc.Markdown, "- "+strconv.Itoa(i+1)+" "+s) {
			t.Fatalf("grouped ordinal for %s:\n%s", s, doc.Markdown)
		}
	}
}

func TestValidateRowNumberVar(t *testing.T) {
	cols := []TableColumnSpec{{Header: "A", Template: "{t}"}}
	iv := map[string]VarSpec{"t": {Paths: []string{"t"}}}
	for _, ok := range []SectionSpec{
		{},
		{RowNumberVar: "n", Columns: cols},
		{RowNumberVar: "_n2", ItemTemplate: "{_n2}"},
		{RowNumberVar: strings.Repeat("n", MaxRowNumberVarLen), ItemBlockTemplate: "x"},
	} {
		if msg := ValidateRowNumberVar(ok); msg != "" {
			t.Fatalf("%+v: %s", ok, msg)
		}
	}
	for _, bad := range []SectionSpec{
		{RowNumberVar: "9n", Columns: cols},
		{RowNumberVar: "a-b", Columns: cols},
		{RowNumberVar: strings.Repeat("n", MaxRowNumberVarLen+1), Columns: cols},
		{RowNumberVar: "t", Columns: cols, ItemVars: iv},
		{RowNumberVar: "index1", Columns: cols},
		{RowNumberVar: "keep", Columns: cols, RequireItemVar: "keep"},
	} {
		if msg := ValidateRowNumberVar(bad); !strings.Contains(msg, RowNumberVarErrName) {
			t.Fatalf("%+v: %q", bad, msg)
		}
	}
	for _, bad := range []SectionSpec{
		{RowNumberVar: "n"},
		{RowNumberVar: "n", Columns: cols, AutoColumns: &AutoColumnsSpec{}},
	} {
		if msg := ValidateRowNumberVar(bad); !strings.Contains(msg, RowNumberVarErrRender) {
			t.Fatalf("%+v: %q", bad, msg)
		}
	}
}

// FuzzDSLRowNumberVar drives `rowNumberVar` over fuzzed track listings. Invariants: no panic, the numbers in the
// first column are exactly 1..rows in order, records never exceed the cap, and 10x input stays inside the shared
// linear time ceiling.
func FuzzDSLRowNumberVar(f *testing.F) {
	f.Add(trackBody, 25, true)
	f.Add(`{"sets":[{"song":[{"name":"x"},"y",null,[1],{"name":"z"}]},"bad",{"song":{"name":"lone"}}]}`, 2, true)
	f.Add(`{"sets":[]}`, 0, false)
	f.Add(`{}`, 600, false)

	f.Fuzz(func(t *testing.T, rawJSON string, limit int, after bool) {
		if len(rawJSON) > 64<<10 {
			t.Skip()
		}
		if limit < 0 || limit > MaxCollectionItems {
			limit = 25
		}
		sec := SectionSpec{
			RowNumberVar:      "n",
			Limit:             limit,
			LimitAfterRequire: after,
			Columns:           []TableColumnSpec{{Header: "#", Template: "{n}"}, {Header: "Song", Template: "{t}"}},
			RecordFields:      map[string]string{"n": "{n}"},
		}
		spec := trackSpec(sec)
		for _, s := range spec.Emit.Sections {
			if msg := ValidateRowNumberVar(s); msg != "" {
				t.Fatalf("fuzz section must validate: %s", msg)
			}
			if msg := ValidateLimitAfterRequire(s); msg != "" {
				t.Fatalf("fuzz section must validate: %s", msg)
			}
		}
		in := Input{Body: rawJSON, URL: "https://example.com/setlist"}
		doc, ok := Execute(spec, in, ExecuteOptions{})
		if ok && doc != nil {
			if len(doc.Records) > MaxCollectionItems+1 {
				t.Fatalf("records exceed cap: %d", len(doc.Records))
			}
			for i, rec := range doc.Records {
				if rec["n"] != strconv.Itoa(i+1) {
					t.Fatalf("record %d numbered %v", i, rec["n"])
				}
			}
		}

		if len(rawJSON) > 0 && len(rawJSON) <= 4<<10 {
			var parsed map[string]any
			if json.Unmarshal([]byte(rawJSON), &parsed) == nil && parsed != nil {
				sets, _ := parsed["sets"].([]any)
				big := make([]any, 0, len(sets)*10)
				for r := 0; r < 10; r++ {
					big = append(big, sets...)
				}
				parsed["sets"] = big
				if b, err := json.Marshal(parsed); err == nil {
					t0 := time.Now()
					_, _ = Execute(spec, Input{Body: string(b), URL: in.URL}, ExecuteOptions{})
					assertFuzz10xTimeCeiling(t, "FuzzDSLRowNumberVar(10x)", time.Since(t0))
				}
			}
		}
	})
}
