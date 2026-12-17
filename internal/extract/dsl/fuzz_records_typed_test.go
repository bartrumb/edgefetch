package dsl

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzDSLRecordTypes drives typed record coercion (`recordTypes`, PRIMITIVES-RFC P1) and the Stage 3 record
// backstop with arbitrary JSON values, types, and separators. Invariants: no panic, bounded arrays,
// finite numbers only, valid UTF-8 strings with no raw `<`/newlines, and no executable URI schemes survive Stage 3.
func FuzzDSLRecordTypes(f *testing.F) {
	seeds := []struct{ body, typ, sep string }{
		{`{"v":"42"}`, "int", ""},
		{`{"v":1e309}`, "number", ""},
		{`{"v":"NaN"}`, "number", ""},
		{`{"v":true}`, "bool", ""},
		{`{"v":["a","javascript:alert(1)","<b>x</b>",1,null,{"o":1}]}`, "array", ""},
		{`{"v":"a;b;;c"}`, "array", ";"},
		{"{\"v\":\"x\\u202e\\u200by\"}", "string", ""},
		{`{"v":-9223372036854775809}`, "int", ""},
	}
	for _, s := range seeds {
		f.Add(s.body, s.typ, s.sep)
	}
	f.Fuzz(func(t *testing.T, body, typ, sep string) {
		if len(body) > 1<<16 || len(sep) > 16 {
			return
		}
		if !ValidRecordType(typ) {
			typ = "string"
		}
		spec := Spec{
			Source: SourceSpec{Kind: "json"},
			Vars:   map[string]VarSpec{"v": {Paths: []string{"v"}}},
			Emit: EmitSpec{
				TitleTemplate: "T",
				RecordFields:  map[string]string{"tpl": "{v}"},
				RecordTypes: map[string]RecordTypeSpec{
					"tpl":  {Type: typ, Sep: sep},
					"raw":  {Type: typ, Path: "v", Sep: sep, KeepEmpty: true},
					"list": {Type: "array", Path: "v"},
				},
			},
		}
		doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok || doc == nil {
			return
		}
		for _, rec := range doc.Records {
			for k, v := range rec {
				checkFuzzRecordValue(t, k, v)
			}
		}
		if _, err := json.Marshal(doc.Records); err != nil {
			t.Fatalf("records not JSON-encodable: %v", err)
		}
	})
}

func checkFuzzRecordValue(t *testing.T, k string, v any) {
	t.Helper()
	switch tv := v.(type) {
	case nil, bool, int64:
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			t.Fatalf("%s: non-finite number %v", k, tv)
		}
	case string:
		if !utf8.ValidString(tv) || strings.ContainsAny(tv, "<\n\r\t") || hasExecutableURISchemePrefix(tv) {
			t.Fatalf("%s: unsanitized record string %q", k, tv)
		}
	case []any:
		if len(tv) > MaxRecordArrayItems {
			t.Fatalf("%s: array len %d exceeds cap", k, len(tv))
		}
		for _, el := range tv {
			if _, nested := el.([]any); nested {
				t.Fatalf("%s: nested array in record", k)
			}
			checkFuzzRecordValue(t, k, el)
		}
	default:
		t.Fatalf("%s: unexpected record value type %T", k, v)
	}
}
