package extract

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func TestValidateDSLV2RecordTypesGo(t *testing.T) {
	good := dsl.Spec{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{
		RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Type: "int"}, "b": {Type: "array", Path: "tags", Sep: ";"}},
		Sections:    []dsl.SectionSpec{{RecordTypes: map[string]dsl.RecordTypeSpec{"c": {Type: "bool"}}}},
	}}
	if err := validateDSLV2SpecGo("t", good, 0); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}
	bad := []dsl.Spec{
		{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Type: "object"}}}},
		{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{Sections: []dsl.SectionSpec{{RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Type: "float"}}}}}},
		{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Type: "array", Sep: strings.Repeat("x", 17)}}}},
		{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Path: strings.Repeat("p", 257)}}}},
	}
	for i, b := range bad {
		if err := validateDSLV2SpecGo("t", b, 0); err == nil {
			t.Errorf("bad spec %d accepted", i)
		}
	}
}

// TestPackStrictValidatorAcceptsRecordTypeShorthand: signed packs go through the strict reflect validator,
// which must accept the `recordTypes: {k: bool}` string shorthand that dsl.RecordTypeSpec.UnmarshalJSON accepts.
func TestPackStrictValidatorAcceptsRecordTypeShorthand(t *testing.T) {
	ty := reflect.TypeOf(dsl.EmitSpec{})
	ok := map[string]any{"recordTypes": map[string]any{"a": "bool", "b": map[string]any{"type": "array", "path": "x"}}}
	if err := validateValueAgainstReflectTypeGo(ok, ty, "emit"); err != nil {
		t.Fatalf("shorthand rejected: %v", err)
	}
	for _, bad := range []any{
		map[string]any{"recordTypes": map[string]any{"a": 1.0}},
		map[string]any{"recordTypes": map[string]any{"a": map[string]any{"typ": "bool"}}},
	} {
		if err := validateValueAgainstReflectTypeGo(bad, ty, "emit"); err == nil {
			t.Errorf("bad recordTypes accepted: %#v", bad)
		}
	}
}

// TestDSLV2RecordTypesSchemaAndCompilerAgree keeps the JS schema generator's DSL_V2_RECORD_TYPES in lockstep with dsl.ValidRecordType.
func TestDSLV2RecordTypesSchemaAndCompilerAgree(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	m := regexp.MustCompile(`DSL_V2_RECORD_TYPES = new Set\(\[([^\]]*)\]\)`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("DSL_V2_RECORD_TYPES not found in adapter-schema-and-docs.mjs")
	}
	var js []string
	for _, q := range regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(m[1], -1) {
		js = append(js, string(q[1]))
	}
	sort.Strings(js)
	want := append([]string(nil), dsl.RecordTypes...)
	sort.Strings(want)
	if strings.Join(want, ",") != "array,bool,int,map,number,object,objects,string" {
		t.Fatalf("dsl.RecordTypes = %v; update this pin with the RFC P1 type table", dsl.RecordTypes)
	}
	if strings.Join(js, ",") != strings.Join(want, ",") {
		t.Fatalf("JS record types %v != %v", js, want)
	}
	for _, ty := range js {
		if !dsl.ValidRecordType(ty) {
			t.Errorf("Go compiler rejects JS-schema record type %q", ty)
		}
	}
	if dsl.ValidRecordType("unknown_type") {
		t.Error("Go compiler accepts a type the schema does not")
	}
}
