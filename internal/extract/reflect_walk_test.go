package extract

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func TestWalkPathRendersLikeEagerConcatenation(t *testing.T) {
	p := newWalkPath("dslV2")
	p.field("records")
	p.index(3)
	p.mapKey(reflect.ValueOf("price"))
	p.field("path")
	want := "dslV2" + ".records" + "[3]" + ".price" + ".path"
	if got := p.String(); got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
	p.pop()
	p.pop()
	if got := p.String(); got != "dslV2.records[3]" {
		t.Fatalf("after pop: %q", got)
	}
}

type reachLeaf struct{ N int }

type reachRec struct {
	Next *reachRec
	Leaf []reachLeaf
	Cond *dsl.ConditionSpec
}

type reachRecNoCond struct {
	Next  *reachRecNoCond
	Items map[string][]reachLeaf
}

func TestTypeReachIsExactOnRecursiveTypes(t *testing.T) {
	cases := []struct {
		typ  reflect.Type
		want bool
	}{
		{reflect.TypeOf(dsl.Spec{}), true},
		{reflect.TypeOf(reachRec{}), true},
		{reflect.TypeOf(&reachRec{}), true},
		{reflect.TypeOf(reachLeaf{}), false},
		{reflect.TypeOf(reachRecNoCond{}), false},
		{reflect.TypeOf([]any{}), true}, // interfaces may hold anything
	}
	for _, c := range cases {
		if got := mayHoldConditionSpec.may(c.typ); got != c.want {
			t.Errorf("mayHoldConditionSpec(%v) = %v, want %v", c.typ, got, c.want)
		}
	}
	if !mayHoldPathField.may(reflect.TypeOf(dsl.Spec{})) {
		t.Error("dsl.Spec must be able to hold a path-ish field")
	}
	if mayHoldPathField.may(reflect.TypeOf(reachLeaf{})) {
		t.Error("reachLeaf has no path-ish field")
	}
}

func TestStrictKeyErrorKeepsNestedLabel(t *testing.T) {
	type inner struct {
		A string `json:"a"`
	}
	type outer struct {
		Items []inner `json:"items"`
	}
	v := map[string]any{"items": []any{map[string]any{"a": "x"}, map[string]any{"bogus": 1}}}
	err := validateValueAgainstReflectTypePathStr(v, reflect.TypeOf(outer{}), "manifest")
	if err == nil || !strings.HasPrefix(err.Error(), `manifest.items[1]: unknown or case-mismatched JSON key "bogus"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestPathWalkErrorLabel(t *testing.T) {
	type field struct {
		Path string `json:"path"`
	}
	type holder struct {
		Fields map[string][]field `json:"fields"`
		Other  reachLeaf          `json:"other"`
	}
	v := holder{Fields: map[string][]field{"price": {{Path: "ok"}, {Path: "a[*][*]"}}}}
	err := validateDSLV2Paths(reflect.ValueOf(v), "dslV2", false)
	if err == nil || !strings.HasPrefix(err.Error(), "dslV2.fields.price[1].path: path ") {
		t.Fatalf("err = %v", err)
	}
	if err := validateDSLV2Paths(reflect.ValueOf(holder{}), "dslV2", false); err != nil {
		t.Fatalf("empty holder: %v", err)
	}
}
