package dsl

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestRecordTypeSpecUnmarshalShorthandAndObject(t *testing.T) {
	var em EmitSpec
	raw := `{"recordFields":{"n":"{n}"},"recordTypes":{"n":"int","tags":{"type":"array","path":"tags"},"names":{"type":"array","sep":"; "}}}`
	if err := json.Unmarshal([]byte(raw), &em); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := map[string]RecordTypeSpec{
		"n":     {Type: "int"},
		"tags":  {Type: "array", Path: "tags"},
		"names": {Type: "array", Sep: "; "},
	}
	if !reflect.DeepEqual(em.RecordTypes, want) {
		t.Fatalf("RecordTypes = %#v, want %#v", em.RecordTypes, want)
	}
}

func TestCoerceRecordValueTable(t *testing.T) {
	cases := []struct {
		name string
		spec RecordTypeSpec
		in   any
		want any
		ok   bool
	}{
		{"int from string", RecordTypeSpec{Type: "int"}, "42", int64(42), true},
		{"int from float string truncates", RecordTypeSpec{Type: "int"}, "42.9", int64(42), true},
		{"int from json number", RecordTypeSpec{Type: "int"}, json.Number("7"), int64(7), true},
		{"int invalid", RecordTypeSpec{Type: "int"}, "abc", nil, false},
		{"int empty", RecordTypeSpec{Type: "int"}, "", nil, false},
		{"int huge rejected", RecordTypeSpec{Type: "int"}, "1e300", nil, false},
		{"int 2^63 float rejected", RecordTypeSpec{Type: "int"}, float64(0x1p63), nil, false},
		{"int 2^63 string rejected", RecordTypeSpec{Type: "int"}, "9223372036854775808", nil, false},
		{"int 1e20 float rejected", RecordTypeSpec{Type: "int"}, float64(1e20), nil, false},
		{"int below -2^63 rejected", RecordTypeSpec{Type: "int"}, float64(-0x1p63 - 2048), nil, false},
		{"int NaN rejected", RecordTypeSpec{Type: "int"}, math.NaN(), nil, false},
		{"int Inf rejected", RecordTypeSpec{Type: "int"}, math.Inf(1), nil, false},
		{"int min int64 accepted", RecordTypeSpec{Type: "int"}, float64(-0x1p63), int64(math.MinInt64), true},
		{"int largest float below 2^63 accepted", RecordTypeSpec{Type: "int"}, float64(9223372036854774784), int64(9223372036854774784), true},
		{"number from string", RecordTypeSpec{Type: "number"}, "0.00123", 0.00123, true},
		{"number NaN rejected", RecordTypeSpec{Type: "number"}, "NaN", nil, false},
		{"number Inf rejected", RecordTypeSpec{Type: "number"}, "+Inf", nil, false},
		{"bool true string", RecordTypeSpec{Type: "bool"}, "true", true, true},
		{"bool False string", RecordTypeSpec{Type: "bool"}, "False", false, true},
		{"bool native", RecordTypeSpec{Type: "bool"}, false, false, true},
		{"bool garbage", RecordTypeSpec{Type: "bool"}, "yes", nil, false},
		{"array from json array keeps scalars", RecordTypeSpec{Type: "array"}, []any{"a", json.Number("2"), true, map[string]any{"x": 1}, nil, " "}, []any{"a", float64(2), true}, true},
		{"array from split string", RecordTypeSpec{Type: "array", Sep: ";"}, "a; b;;c ", []any{"a", "b", "c"}, true},
		{"array from string no sep is single", RecordTypeSpec{Type: "array"}, "solo", []any{"solo"}, true},
		{"array empty", RecordTypeSpec{Type: "array"}, []any{}, nil, false},
		{"string default", RecordTypeSpec{}, "  x ", "x", true},
		{"string from number", RecordTypeSpec{Type: "string"}, json.Number("3.50"), "3.5", true},
	}
	for _, tc := range cases {
		got, ok := coerceRecordValue(tc.in, tc.spec)
		if ok != tc.ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: coerceRecordValue(%#v) = (%#v,%v), want (%#v,%v)", tc.name, tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestCoerceRecordArrayIsCapped(t *testing.T) {
	in := make([]any, MaxRecordArrayItems+50)
	for i := range in {
		in[i] = "v"
	}
	got, ok := coerceRecordValue(in, RecordTypeSpec{Type: "array"})
	if !ok || len(got.([]any)) != MaxRecordArrayItems {
		t.Fatalf("array not capped: ok=%v len=%d", ok, len(got.([]any)))
	}
}

func TestExecuteTypedRecordsSectionAndEmit(t *testing.T) {
	body := `{"name":"Pkg","stars":"1200","tags":["x","javascript:alert(1)","<b>y</b>"],"items":[{"id":"1","score":"0.5","ok":true,"labels":["a","b"]},{"id":"2","score":"bad","ok":false}]}`
	spec := Spec{
		DSL:    2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"name":  {Paths: []string{"name"}},
			"stars": {Paths: []string{"stars"}},
		},
		Emit: EmitSpec{
			TitleTemplate: "{name}",
			Sections: []SectionSpec{{
				Heading:   "Items",
				ArrayPath: "items",
				ItemVars:  map[string]VarSpec{"id": {Paths: []string{"id"}}, "score": {Paths: []string{"score"}}},
				Columns:   []TableColumnSpec{{Header: "ID", Template: "{id}"}},
				RecordFields: map[string]string{
					"id":    "{id}",
					"score": "{score}",
				},
				RecordTypes: map[string]RecordTypeSpec{
					"id":     {Type: "int"},
					"score":  {Type: "number"},
					"ok":     {Type: "bool", Path: "ok"},
					"labels": {Type: "array", Path: "labels"},
				},
			}},
		},
	}
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/p"}, ExecuteOptions{})
	if !ok {
		t.Fatalf("Execute failed")
	}
	want := []map[string]any{
		{"id": int64(1), "score": 0.5, "ok": true, "labels": []any{"a", "b"}},
		{"id": int64(2), "ok": false},
	}
	if !reflect.DeepEqual(doc.Records, want) {
		t.Fatalf("records = %#v\nwant %#v", doc.Records, want)
	}

	// Emit-level typed fields with keepEmpty -> null, and Stage 3 sanitizes array strings.
	spec.Emit.Sections = nil
	spec.Emit.RecordFields = map[string]string{"stars": "{stars}", "name": "{name}"}
	spec.Emit.RecordTypes = map[string]RecordTypeSpec{
		"stars":   {Type: "int"},
		"tags":    {Type: "array", Path: "tags"},
		"missing": {Type: "array", Path: "nope"},
	}
	spec.Emit.KeepEmptyRecordFields = true
	doc, ok = Execute(spec, Input{Body: body, URL: "https://example.com/p"}, ExecuteOptions{})
	if !ok || len(doc.Records) != 1 {
		t.Fatalf("Execute emit failed: ok=%v recs=%v", ok, doc)
	}
	rec := doc.Records[0]
	if rec["stars"] != int64(1200) || rec["name"] != "Pkg" {
		t.Fatalf("emit record = %#v", rec)
	}
	if v, has := rec["missing"]; !has || v != nil {
		t.Fatalf("keepEmpty typed field should be null, got %#v (present=%v)", v, has)
	}
	tags, _ := rec["tags"].([]any)
	if len(tags) != 2 || tags[0] != "x" || strings.Contains(tags[1].(string), "<") {
		t.Fatalf("array strings must be Stage-3 sanitized and executable URIs dropped, got %#v", tags)
	}
}

func TestRecordTypeKeepEmptyPerField(t *testing.T) {
	obj := map[string]any{"n": "abc"}
	rec := buildRecord(nil, map[string]RecordTypeSpec{
		"kept":    {Type: "int", Path: "n", KeepEmpty: true},
		"dropped": {Type: "int", Path: "n"},
	}, false, func(string) string { return "" }, obj)
	if v, has := rec["kept"]; !has || v != nil {
		t.Fatalf("per-field keepEmpty should emit null, got %#v (present=%v)", v, has)
	}
	if _, has := rec["dropped"]; has {
		t.Fatalf("invalid typed value without keepEmpty must be omitted: %#v", rec)
	}
}

func TestRecordTypeOmitEmptyOverridesScopeKeepEmpty(t *testing.T) {
	lookup := func(name string) string {
		if name == "name" {
			return "Sample"
		}
		return ""
	}
	cases := []struct {
		name      string
		keepScope bool
		ts        RecordTypeSpec
		wantHas   bool
	}{
		{"scope keep emits null", true, RecordTypeSpec{Type: "string"}, true},
		{"omitEmpty drops under scope keep", true, RecordTypeSpec{Type: "string", OmitEmpty: true}, false},
		{"omitEmpty without scope keep", false, RecordTypeSpec{Type: "string", OmitEmpty: true}, false},
		{"per-field keepEmpty wins", false, RecordTypeSpec{Type: "string", KeepEmpty: true}, true},
	}
	for _, tc := range cases {
		rec := buildRecord(map[string]string{"code": "{code}", "name": "{name}", "desc": "{desc}"},
			map[string]RecordTypeSpec{"desc": tc.ts}, tc.keepScope, lookup, nil)
		if _, has := rec["desc"]; has != tc.wantHas {
			t.Errorf("%s: desc present=%v, want %v (%#v)", tc.name, has, tc.wantHas, rec)
		}
		if tc.keepScope {
			if v, has := rec["code"]; !has || v != "" {
				t.Errorf("%s: untyped empty field must stay \"\" under scope keep, got %#v", tc.name, rec)
			}
		}
		if rec["name"] != "Sample" {
			t.Errorf("%s: name = %#v", tc.name, rec["name"])
		}
	}
	var ts RecordTypeSpec
	if err := ts.UnmarshalJSON([]byte(`{"type":"string","omitEmpty":true}`)); err != nil || !ts.OmitEmpty {
		t.Fatalf("omitEmpty must decode: %v %#v", err, ts)
	}
}

func TestPaginationTotalPathCountsArrays(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "json"},
		Emit: EmitSpec{
			TitleTemplate: "T",
			Sections: []SectionSpec{{
				Heading: "Rows", ArrayPath: "results", ItemTemplate: "- {name}",
				ItemVars: map[string]VarSpec{"name": {Paths: []string{"name"}}},
			}},
			Pagination: &PaginationSpec{TotalPath: "results"},
		},
	}
	body := `{"results":[{"name":"a"},{"name":"b"},{"name":"c"}]}`
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute failed")
	}
	if doc.Total == nil || *doc.Total != 3 {
		t.Fatalf("totalPath over an array should count its elements, got total=%v", doc.Total)
	}
}

func TestDSLFloatBoundsInCollectionsAndDateParts(t *testing.T) {
	abstract := reconstructInvertedAbstract(map[string]any{
		"alpha": []any{float64(0), float64(1e20), float64(3e9)},
		"beta":  []any{float64(1), float64(0x1p63)},
	})
	if abstract != "alpha beta" {
		t.Fatalf("reconstructInvertedAbstract = %q, want %q", abstract, "alpha beta")
	}
	gotDate := formatExtractedValue([]any{float64(2024), float64(1e20), float64(5)}, VarSpec{Format: "date_parts"}, nil, "https://example.com", ExecuteOptions{})
	if gotDate != "2024-05" {
		t.Fatalf("legacy date_parts with 1e20 = %q, want %q", gotDate, "2024-05")
	}
}
