package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func f64(v float64) *float64 { return &v }

func TestEvalConditionOperators(t *testing.T) {
	obj := map[string]any{
		"desc":    "Alpha",
		"purpose": "Beta",
		"same":    "Alpha",
		"items":   []any{"a", "b"},
		"one":     []any{map[string]any{"x": 1.0}},
		"meta":    map[string]any{"k1": 1.0, "k2": 2.0, "k3": 3.0},
		"name":    "héllo",
		"type":    "https://api.example.gov/problems/NotFound",
		"price":   "10",
		"msrp":    "12.5",
	}
	vars := map[string]string{"purposeVar": "Beta", "descVar": "Alpha", "msrpVar": "12.5"}
	lookup := func(k string) string { return vars[k] }
	cases := []struct {
		name string
		cond ConditionSpec
		want bool
	}{
		{"valueVar equals", ConditionSpec{Field: "desc", Op: "equals", ValueVar: "descVar"}, true},
		{"valueVar notEquals", ConditionSpec{Field: "desc", Op: "notEquals", ValueVar: "purposeVar"}, true},
		{"valueVar numeric lt", ConditionSpec{Field: "price", Op: "lt", ValueVar: "msrpVar"}, true},
		{"matches", ConditionSpec{Field: "type", Op: "matches", Value: `/problems/[A-Z]\w+$`}, true},
		{"matches ignoreCase", ConditionSpec{Field: "type", Op: "matches", Value: `notfound$`, IgnoreCase: true}, true},
		{"matches no", ConditionSpec{Field: "desc", Op: "matches", Value: `^Beta`}, false},
		{"lenEq array", ConditionSpec{Field: "one", Op: "lenEq", Num: f64(1)}, true},
		{"lenGte array", ConditionSpec{Field: "items", Op: "lenGte", Value: "2"}, true},
		{"lenLte object", ConditionSpec{Field: "meta", Op: "lenLte", Num: f64(2)}, false},
		{"lenEq runes", ConditionSpec{Field: "name", Op: "lenEq", Num: f64(5)}, true},
		{"lenEq missing is 0", ConditionSpec{Field: "nope", Op: "lenEq", Num: f64(0)}, true},
		{"not", ConditionSpec{Field: "desc", Op: "equals", Value: "Alpha", Not: true}, false},
		{"all", ConditionSpec{All: []ConditionSpec{{Field: "desc", Op: "exists"}, {Field: "purpose", Op: "prefix", Value: "B"}}}, true},
		{"all fails", ConditionSpec{All: []ConditionSpec{{Field: "desc", Op: "exists"}, {Field: "purpose", Op: "prefix", Value: "Z"}}}, false},
		{"any", ConditionSpec{Any: []ConditionSpec{{Field: "desc", Op: "equals", Value: "Z"}, {Field: "same", Op: "equals", Value: "Alpha"}}}, true},
		{"not any", ConditionSpec{Not: true, Any: []ConditionSpec{{Field: "desc", Op: "equals", Value: "Z"}}}, true},
		{"nested all/any", ConditionSpec{All: []ConditionSpec{{Any: []ConditionSpec{{Field: "items", Op: "lenEq", Num: f64(2)}}}}}, true},
	}
	for _, c := range cases {
		if got := EvalCondition(c.cond, nil, obj, lookup); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestEvalConditionDepthCapFailsClosed(t *testing.T) {
	leaf := ConditionSpec{Op: "truthy", Field: "x"}
	c := leaf
	for i := 0; i < MaxConditionDepth+2; i++ {
		c = ConditionSpec{All: []ConditionSpec{c}}
	}
	if EvalCondition(c, nil, map[string]any{"x": true}, nil) {
		t.Fatal("condition nested beyond MaxConditionDepth must evaluate false")
	}
}

func TestValidateConditionTree(t *testing.T) {
	good := []ConditionSpec{
		{Field: "a", Op: "matches", Value: `^\d+$`},
		{All: []ConditionSpec{{Field: "a", Op: "exists"}, {Any: []ConditionSpec{{Field: "b", Op: "lenEq", Num: f64(1)}}}}},
	}
	for i, g := range good {
		if err := ValidateConditionTree(g, true); err != nil {
			t.Errorf("good[%d] rejected: %v", i, err)
		}
	}
	deep := ConditionSpec{Field: "x", Op: "exists"}
	for i := 0; i < MaxConditionDepth+1; i++ {
		deep = ConditionSpec{All: []ConditionSpec{deep}}
	}
	many := ConditionSpec{}
	for i := 0; i < MaxConditionLeaves+1; i++ {
		many.Any = append(many.Any, ConditionSpec{Field: "x", Op: "exists"})
	}
	bad := map[string]struct {
		c         ConditionSpec
		allowVars bool
	}{
		"bad op":            {ConditionSpec{Op: "between"}, true},
		"bad regex":         {ConditionSpec{Op: "matches", Value: `(`}, true},
		"long regex":        {ConditionSpec{Op: "matches", Value: strings.Repeat("a", MaxConditionRegexBytes+1)}, true},
		"group with op":     {ConditionSpec{Op: "equals", All: []ConditionSpec{{Op: "exists"}}}, true},
		"too deep":          {deep, true},
		"too many leaves":   {many, true},
		"var without vars":  {ConditionSpec{Var: "v", Op: "truthy"}, false},
		"valueVar w/o vars": {ConditionSpec{Field: "a", Op: "equals", ValueVar: "v"}, false},
		"len without rhs":   {ConditionSpec{Field: "a", Op: "lenEq"}, true},
	}
	for name, b := range bad {
		if err := ValidateConditionTree(b.c, b.allowVars); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestGuardRejectWhenRequireWhen(t *testing.T) {
	g := &GuardSpec{
		RejectWhen:  []ConditionSpec{{Field: "type", Op: "contains", Value: "/problems/"}},
		RequireWhen: []ConditionSpec{{Field: "features", Op: "lenGte", Num: f64(1)}},
	}
	if !evalPostParseGuard(map[string]any{"features": []any{1.0}}, g) {
		t.Fatal("valid payload rejected")
	}
	if evalPostParseGuard(map[string]any{"type": "https://x/problems/NotFound", "features": []any{1.0}}, g) {
		t.Fatal("rejectWhen did not reject")
	}
	if evalPostParseGuard(map[string]any{"features": []any{}}, g) {
		t.Fatal("requireWhen did not reject")
	}
}

func TestVariantWhenCondition(t *testing.T) {
	mk := func(title string) Spec {
		return Spec{Source: SourceSpec{Kind: "json"}, Emit: EmitSpec{TitleTemplate: title}}
	}
	spec := Spec{Variants: []VariantSpec{
		{When: ShapePredicate{HasPath: "results", Condition: &ConditionSpec{Field: "results", Op: "lenEq", Num: f64(1)}}, Spec: mk("Single")},
		{When: ShapePredicate{HasPath: "results"}, Spec: mk("List")},
	}}
	for body, want := range map[string]string{
		`{"results":[{"a":1}]}`:         "Single",
		`{"results":[{"a":1},{"a":2}]}`: "List",
	} {
		doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok || doc.Title != want {
			t.Errorf("%s: got ok=%v title=%q want %q", body, ok, func() string {
				if doc == nil {
					return ""
				}
				return doc.Title
			}(), want)
		}
	}
}

func TestConditionSpecJSONRoundTrip(t *testing.T) {
	raw := `{"not":true,"any":[{"field":"a","op":"lenEq","num":1},{"field":"b","op":"equals","valueVar":"c"}]}`
	var c ConditionSpec
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	if !c.Not || len(c.Any) != 2 || c.Any[1].ValueVar != "c" {
		t.Fatalf("decoded %#v", c)
	}
}
