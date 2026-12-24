package extract

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func TestValidateDSLV2RecordTypesGo(t *testing.T) {
	good := dsl.Spec{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{
		RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Type: "int"}, "b": {Type: "array", Path: "tags", Sep: ";"}},
		Sections:    []dsl.SectionSpec{{RecordTypes: map[string]dsl.RecordTypeSpec{"c": {Type: "bool"}}}},
	}}
	if err := validateDSLV2Spec("t", good, 0); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}
	bad := []dsl.Spec{
		{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Type: "object"}}}},
		{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{Sections: []dsl.SectionSpec{{RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Type: "float"}}}}}},
		{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Type: "array", Sep: strings.Repeat("x", 17)}}}},
		{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{RecordTypes: map[string]dsl.RecordTypeSpec{"a": {Path: strings.Repeat("p", 257)}}}},
	}
	for i, b := range bad {
		if err := validateDSLV2Spec("t", b, 0); err == nil {
			t.Errorf("bad spec %d accepted", i)
		}
	}
}

// TestStrictValidatorAcceptsRecordTypeShorthand: manifests go through the strict reflect validator,
// which must accept the `recordTypes: {k: bool}` string shorthand that dsl.RecordTypeSpec.UnmarshalJSON accepts.
func TestStrictValidatorAcceptsRecordTypeShorthand(t *testing.T) {
	ty := reflect.TypeOf(dsl.EmitSpec{})
	ok := map[string]any{"recordTypes": map[string]any{"a": "bool", "b": map[string]any{"type": "array", "path": "x"}}}
	if err := validateValueAgainstReflectTypePathStr(ok, ty, "emit"); err != nil {
		t.Fatalf("shorthand rejected: %v", err)
	}
	for _, bad := range []any{
		map[string]any{"recordTypes": map[string]any{"a": 1.0}},
		map[string]any{"recordTypes": map[string]any{"a": map[string]any{"typ": "bool"}}},
	} {
		if err := validateValueAgainstReflectTypePathStr(bad, ty, "emit"); err == nil {
			t.Errorf("bad recordTypes accepted: %#v", bad)
		}
	}
}

func TestDSLV2RecordTypeNames(t *testing.T) {
	want := slices.Sorted(slices.Values(dsl.RecordTypes))
	if strings.Join(want, ",") != "array,bool,int,map,number,object,objects,string" {
		t.Fatalf("dsl.RecordTypes = %v", dsl.RecordTypes)
	}
	for _, ty := range want {
		if !dsl.ValidRecordType(ty) {
			t.Errorf("Go compiler rejects record type %q", ty)
		}
	}
	if dsl.ValidRecordType("unknown_type") {
		t.Error("Go compiler accepts an unknown record type")
	}
}
