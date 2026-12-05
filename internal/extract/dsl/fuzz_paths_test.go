package dsl

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzDSLPaths drives PRIMITIVES-RFC P5 path resolution (negative indices, `[*]` fan-out, `*` map segment)
// with arbitrary JSON bodies and path strings, both directly and through var `paths` / `join`, typed array
// records, and table columns. Invariants: no panic, deterministic results (the `*` segment never depends
// on map iteration order), fan-out lists capped at MaxPathFanOutResults with no nil elements, never more
// than MaxPathFanOuts nested fan-outs honoured, and valid UTF-8 Markdown.
func FuzzDSLPaths(f *testing.F) {
	seeds := []struct{ body, path string }{
		{`{"items":[{"t":"a"},{"t":"b"}]}`, "items[-1].t"},
		{`{"items":[{"t":"a"},{"t":"b"}]}`, "items.-2.t"},
		{`{"items":[{"t":"a","tags":["x","y"]},{"t":"b"}]}`, "items[*].tags"},
		{`{"a":[{"b":[{"c":1},{"c":2}]},{"b":[]}]}`, "a[*].b[*].c"},
		{`{"a":[{"b":[{"c":[{"d":1}]}]}]}`, "a[*].b[*].c[*].d"},
		{`{"620":{"success":true,"data":{"name":"Portal 2"}},"400":{"data":{"name":"Portal"}}}`, "*.data.name"},
		{`{"*":{"x":"literal"},"a":{"x":"first"}}`, "*.x"},
		{`[[1,2],[3],null,4]`, "[*]"},
		{`{"v":[{"value":[{"v":"1"},{"v":"-999999"}]}]}`, "v[0].value[-1].v"},
		{`{"a":[]}`, "a[-1]"},
		{`{"a":{"b":1}}`, "a[*]"},
		{`{"a":[1]}`, "a[-9223372036854775808]"},
		{`{"a":[1]}`, "a[*"},
	}
	for _, s := range seeds {
		f.Add(s.body, s.path)
	}
	f.Fuzz(func(t *testing.T, body, path string) {
		if len(body) > 1<<16 || len(path) > 256 {
			return
		}
		root, ok := decodeBoundedJSON([]byte(body), MaxJSONBytes, MaxJSONDepth, 1<<16)
		if !ok {
			return
		}
		got := GetByDotPath(root, path)
		if again := GetByDotPath(root, path); !reflect.DeepEqual(got, again) {
			t.Fatalf("non-deterministic result for %q: %#v vs %#v", path, got, again)
		}
		if PathHasFanOut(path) {
			if arr, isArr := got.([]any); isArr {
				if len(arr) == 0 || len(arr) > MaxPathFanOutResults {
					t.Fatalf("fan-out len %d out of range 1..%d", len(arr), MaxPathFanOutResults)
				}
				for i, el := range arr {
					if el == nil {
						t.Fatalf("fan-out element %d is nil", i)
					}
				}
			}
		}
		if strings.Count(path, "[*]") > MaxPathFanOuts && !strings.Contains(path, "[*][*]") {
			// Beyond the bound the third nested fan-out yields nothing; ValidatePathExpr rejects it at compile time.
			if ValidatePathExpr(path) == nil {
				t.Fatalf("ValidatePathExpr accepted %q", path)
			}
		}
		if FirstNonEmptyPathValue(got) != nil && got == nil {
			t.Fatal("FirstNonEmptyPathValue invented a value")
		}

		if ValidatePathExpr(path) != nil {
			return
		}
		spec := Spec{
			Source: SourceSpec{Kind: "json"},
			Vars: map[string]VarSpec{
				"first":  {Paths: []string{path}},
				"joined": {Paths: []string{path}, Join: " "},
				"n":      {LenOf: path},
			},
			Emit: EmitSpec{
				TitleTemplate: "T {first}",
				Bullets: []BulletSpec{
					{Label: "All", Template: "{joined}"},
					{Label: "N", Template: "{n}"},
				},
				LinksVars:   []string{"joined"},
				RecordTypes: map[string]RecordTypeSpec{"list": {Type: "array", Path: path}, "one": {Type: "string", Path: path}},
				Sections: []SectionSpec{{
					ArrayPath: "items",
					Columns:   []TableColumnSpec{{Header: "V", Paths: []string{path}}},
				}},
			},
		}
		doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok || doc == nil {
			return
		}
		if !utf8.ValidString(doc.Markdown) || !utf8.ValidString(doc.Title) {
			t.Fatal("invalid UTF-8 output")
		}
		for _, rec := range doc.Records {
			if list, isList := rec["list"].([]any); isList && len(list) > MaxRecordArrayItems {
				t.Fatalf("record array len %d exceeds cap", len(list))
			}
		}
	})
}
