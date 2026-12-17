package dsl

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// PRIMITIVES-RFC P1 `type: objects`: typed arrays of objects in records.

func execObjectsSpec(t *testing.T, body string, rt map[string]RecordTypeSpec) []map[string]any {
	t.Helper()
	spec := Spec{
		Source: SourceSpec{Kind: "json"},
		Emit:   EmitSpec{TitleTemplate: "T", RecordTypes: rt},
	}
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatalf("Execute failed for %s", body)
	}
	return doc.Records
}

func TestRecordObjectsBuildsTypedObjects(t *testing.T) {
	body := `{"variants":[
	  {"sku":"A-1","price":"19.50","inventory_quantity":"3","available":true,"tags":"red, blue","images":[{"src":"https://cdn.example.com/a.jpg"},{"alt":"no src"}]},
	  "not-an-object",
	  {"sku":"","price":"x"},
	  {"sku":"B-2","price":7,"available":"false"}
	]}`
	recs := execObjectsSpec(t, body, map[string]RecordTypeSpec{
		"variants": {Type: "objects", Path: "variants", Fields: map[string]RecordTypeSpec{
			"sku":       {Type: "string", Path: "sku"},
			"price":     {Type: "number", Path: "price"},
			"qty":       {Type: "int", Path: "inventory_quantity"},
			"available": {Type: "bool", Path: "available"},
			"tags":      {Type: "array", Path: "tags", Sep: ","},
			"images": {Type: "objects", Path: "images", Fields: map[string]RecordTypeSpec{
				"src": {Path: "src"},
			}},
		}},
	})
	if len(recs) != 1 {
		t.Fatalf("records = %d, want 1", len(recs))
	}
	want := []any{
		map[string]any{
			"sku": "A-1", "price": 19.5, "qty": int64(3), "available": true,
			"tags":   []any{"red", "blue"},
			"images": []any{map[string]any{"src": "https://cdn.example.com/a.jpg"}},
		},
		map[string]any{"sku": "B-2", "price": float64(7), "available": false},
	}
	if got := recs[0]["variants"]; !reflect.DeepEqual(got, want) {
		gj, _ := json.Marshal(got)
		t.Fatalf("variants = %s", gj)
	}
}

func TestRecordObjectsLoneObjectMaxItemsKeepEmptyAndOmission(t *testing.T) {
	rt := map[string]RecordTypeSpec{
		"one": {Type: "objects", Path: "single", Fields: map[string]RecordTypeSpec{"n": {Type: "int", Path: "n"}}},
		"capped": {Type: "objects", Path: "rows", MaxItems: 2, Fields: map[string]RecordTypeSpec{
			"id":   {Path: "id"},
			"note": {Path: "note", KeepEmpty: true},
		}},
		"none":   {Type: "objects", Path: "rows", Fields: map[string]RecordTypeSpec{"missing": {Path: "nope"}}},
		"scalar": {Type: "objects", Path: "single.n", Fields: map[string]RecordTypeSpec{"n": {Path: "n"}}},
	}
	recs := execObjectsSpec(t, `{"single":{"n":"5"},"rows":[{"id":"a"},{"id":"b","note":"hi"},{"id":"c"}]}`, rt)
	if len(recs) != 1 {
		t.Fatalf("records = %d", len(recs))
	}
	r := recs[0]
	if got, want := r["one"], []any{map[string]any{"n": int64(5)}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("one = %#v", got)
	}
	wantCapped := []any{map[string]any{"id": "a", "note": nil}, map[string]any{"id": "b", "note": "hi"}}
	if got := r["capped"]; !reflect.DeepEqual(got, wantCapped) {
		t.Fatalf("capped = %#v", got)
	}
	if _, has := r["none"]; has {
		t.Fatalf("objects with no sub-field values must be omitted, got %#v", r["none"])
	}
	if _, has := r["scalar"]; has {
		t.Fatalf("objects over a scalar must be omitted, got %#v", r["scalar"])
	}
}

func TestRecordObjectsStage3SanitizesNestedStrings(t *testing.T) {
	recs := execObjectsSpec(t, `{"rows":[{"u":"javascript:alert(1)","t":"<b>x</b>\nnext"},{"u":"javascript:void(0)"}]}`,
		map[string]RecordTypeSpec{"rows": {Type: "objects", Path: "rows", Fields: map[string]RecordTypeSpec{
			"u": {Path: "u"}, "t": {Path: "t"}, "tags": {Type: "array", Path: "t"},
		}}})
	if len(recs) != 1 {
		t.Fatalf("records = %d", len(recs))
	}
	enc, _ := json.Marshal(recs[0])
	if strings.Contains(strings.ToLower(string(enc)), "javascript:") || strings.Contains(string(enc), "<") || strings.Contains(string(enc), `\n`) {
		t.Fatalf("unsanitized nested record values: %s", enc)
	}
}

func TestRecordObjectsCellBudgetBoundsOutput(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"rows":[`)
	for i := 0; i < 2000; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"a":"%d","b":"%d","c":["x","y","z"]}`, i, i)
	}
	b.WriteString(`]}`)
	rt := map[string]RecordTypeSpec{}
	for i := 0; i < 8; i++ {
		rt[fmt.Sprintf("r%d", i)] = RecordTypeSpec{Type: "objects", Path: "rows", Fields: map[string]RecordTypeSpec{
			"a": {Path: "a"}, "b": {Path: "b"}, "c": {Type: "array", Path: "c"},
		}}
	}
	recs := execObjectsSpec(t, b.String(), rt)
	cells := 0
	for _, v := range recs[0] {
		arr := v.([]any)
		if len(arr) > MaxRecordArrayItems {
			t.Fatalf("objects len %d exceeds cap", len(arr))
		}
		cells += countRecordObjectCells(arr)
	}
	if cells > MaxRecordObjectCells {
		t.Fatalf("record emitted %d object cells, cap %d", cells, MaxRecordObjectCells)
	}
}

// countRecordObjectCells counts sub-field values the way coerceRecordObjects spends its budget.
func countRecordObjectCells(arr []any) int {
	n := 0
	for _, el := range arr {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		for _, v := range m {
			n++
			if sub, ok := v.([]any); ok {
				if len(sub) > 0 {
					if _, isObj := sub[0].(map[string]any); isObj {
						n += countRecordObjectCells(sub)
						continue
					}
				}
				n += len(sub)
			}
		}
	}
	return n
}

func TestValidateRecordTypeSpecTable(t *testing.T) {
	sub := map[string]RecordTypeSpec{"s": {Path: "s"}}
	many := map[string]RecordTypeSpec{}
	for i := 0; i <= MaxRecordObjectFields; i++ {
		many[fmt.Sprintf("f%d", i)] = RecordTypeSpec{Path: "x"}
	}
	cases := []struct {
		name string
		ts   RecordTypeSpec
		want string
	}{
		{"scalar ok", RecordTypeSpec{Type: "int"}, ""},
		{"objects ok", RecordTypeSpec{Type: "objects", Path: "v", Fields: sub}, ""},
		{"objects no path", RecordTypeSpec{Type: "objects", Fields: sub}, "type objects needs a path"},
		{"objects too many fields", RecordTypeSpec{Type: "objects", Path: "v", Fields: many}, "type objects needs 1..32 fields"},
		{"objects maxItems", RecordTypeSpec{Type: "objects", Path: "v", Fields: sub, MaxItems: 300}, "maxItems must be 0..256"},
		{"fields on int", RecordTypeSpec{Type: "int", Fields: sub}, "fields is only allowed with type objects"},
		{"map ok", RecordTypeSpec{Type: "map", Path: "v"}, ""},
		{"map no path", RecordTypeSpec{Type: "map"}, "type map needs a path"},
		{"bad type", RecordTypeSpec{Type: "set"}, "must be one of"},
	}
	for _, tc := range cases {
		got := ValidateRecordTypeSpec(tc.ts, 0)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: ValidateRecordTypeSpec = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// FuzzDSLRecordObjects drives `type: objects` (PRIMITIVES-RFC P1) with arbitrary JSON bodies, element paths, and
// maxItems. Hard bounds: no panic; deterministic output; every objects value has <= maxItems (<= 256) elements of
// <= 32 sub-fields, nests <= 2 levels, spends <= MaxRecordObjectCells cells per record; strings are Stage 3 clean;
// and one execution finishes well inside a second.
func FuzzDSLRecordObjects(f *testing.F) {
	seeds := []struct {
		body, path, subPath string
		maxItems            int
	}{
		{`{"v":[{"a":"1","n":{"b":[1,2]}},{"a":"<x>"}]}`, "v", "a", 0},
		{`{"v":{"a":"javascript:alert(1)"}}`, "v", "a", 1},
		{`{"v":[[{"a":1}],null,"s",{"a":{"a":{"a":2}}}]}`, "v[*]", "a.a", 3},
		{`{"v":[{"a":["x","y"]},{"a":"1e309"}]}`, "v", "a", 256},
	}
	for _, s := range seeds {
		f.Add(s.body, s.path, s.subPath, s.maxItems)
	}
	f.Fuzz(func(t *testing.T, body, path, subPath string, maxItems int) {
		if len(body) > 1<<16 || path == "" || subPath == "" || len(path) > 256 || len(subPath) > 256 {
			return
		}
		if maxItems < 0 || maxItems > MaxRecordArrayItems {
			maxItems = 0
		}
		inner := RecordTypeSpec{Type: "objects", Path: subPath, MaxItems: maxItems, Fields: map[string]RecordTypeSpec{
			"s": {Path: subPath}, "n": {Type: "number", Path: subPath}, "arr": {Type: "array", Path: subPath},
		}}
		top := RecordTypeSpec{Type: "objects", Path: path, MaxItems: maxItems, Fields: map[string]RecordTypeSpec{
			"s": {Path: subPath, KeepEmpty: true}, "i": {Type: "int", Path: subPath}, "b": {Type: "bool", Path: subPath},
			"arr": {Type: "array", Path: subPath, Sep: ","}, "nested": inner,
		}}
		if msg := ValidateRecordTypeSpec(top, 0); msg != "" {
			t.Fatalf("seed spec invalid: %s", msg)
		}
		rt := map[string]RecordTypeSpec{"o1": top, "o2": top}
		spec := Spec{Source: SourceSpec{Kind: "json"}, Emit: EmitSpec{TitleTemplate: "T", RecordTypes: rt}}
		run := func() ([]byte, []map[string]any) {
			start := time.Now()
			doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("objects execution took %v", d)
			}
			if !ok || doc == nil {
				return nil, nil
			}
			enc, err := json.Marshal(doc.Records)
			if err != nil {
				t.Fatalf("records not JSON-encodable: %v", err)
			}
			return enc, doc.Records
		}
		enc1, recs := run()
		enc2, _ := run()
		if string(enc1) != string(enc2) {
			t.Fatalf("non-deterministic objects output")
		}
		limit := maxItems
		if limit == 0 {
			limit = MaxRecordArrayItems
		}
		for _, rec := range recs {
			cells := 0
			for k, v := range rec {
				arr, ok := v.([]any)
				if !ok {
					t.Fatalf("%s: objects value %T", k, v)
				}
				checkFuzzObjects(t, k, arr, limit, 1)
				cells += countRecordObjectCells(arr)
			}
			if cells > MaxRecordObjectCells {
				t.Fatalf("record spent %d cells > %d", cells, MaxRecordObjectCells)
			}
		}
	})
}

func checkFuzzObjects(t *testing.T, k string, arr []any, limit, depth int) {
	t.Helper()
	if depth > MaxRecordObjectDepth {
		t.Fatalf("%s: objects nested %d levels", k, depth)
	}
	if len(arr) == 0 || len(arr) > limit {
		t.Fatalf("%s: objects len %d (limit %d)", k, len(arr), limit)
	}
	for _, el := range arr {
		m, ok := el.(map[string]any)
		if !ok {
			t.Fatalf("%s: objects element %T", k, el)
		}
		if len(m) > MaxRecordObjectFields {
			t.Fatalf("%s: %d sub-fields", k, len(m))
		}
		for fk, v := range m {
			switch tv := v.(type) {
			case nil, bool, int64:
			case float64:
				if math.IsNaN(tv) || math.IsInf(tv, 0) {
					t.Fatalf("%s.%s: non-finite %v", k, fk, tv)
				}
			case string:
				if !utf8.ValidString(tv) || strings.ContainsAny(tv, "<\n\r\t") || hasExecutableURISchemePrefix(tv) {
					t.Fatalf("%s.%s: unsanitized %q", k, fk, tv)
				}
			case []any:
				if len(tv) > 0 {
					if _, isObj := tv[0].(map[string]any); isObj {
						checkFuzzObjects(t, k+"."+fk, tv, MaxRecordArrayItems, depth+1)
						continue
					}
				}
				if len(tv) > MaxRecordArrayItems {
					t.Fatalf("%s.%s: array len %d", k, fk, len(tv))
				}
			default:
				t.Fatalf("%s.%s: unexpected %T", k, fk, v)
			}
		}
	}
}
