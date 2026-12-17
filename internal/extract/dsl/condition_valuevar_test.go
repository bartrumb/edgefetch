package dsl

import "testing"

func TestEvalConditionValueVar(t *testing.T) {
	vars := map[string]string{"makeName": "Fender", "modelName": "Fender Player Stratocaster", "empty": ""}
	lookup := func(k string) string { return vars[k] }
	cases := []struct {
		name string
		cond ConditionSpec
		cur  any
		want bool
	}{
		{"prefix matches var", ConditionSpec{Op: "prefix", ValueVar: "makeName"}, "Fender Player Stratocaster", true},
		{"prefix var ignoreCase", ConditionSpec{Op: "prefix", ValueVar: "makeName", IgnoreCase: true}, "fender strat", true},
		{"prefix var case-sensitive miss", ConditionSpec{Op: "prefix", ValueVar: "makeName"}, "fender strat", false},
		{"prefix var miss", ConditionSpec{Op: "prefix", ValueVar: "makeName"}, "Stratocaster Knob Set", false},
		{"empty var never prefixes", ConditionSpec{Op: "prefix", ValueVar: "empty"}, "anything", false},
		{"unknown var never prefixes", ConditionSpec{Op: "prefix", ValueVar: "missing"}, "anything", false},
		{"valueVar overrides literal value", ConditionSpec{Op: "equals", Value: "Gibson", ValueVar: "makeName"}, "Fender", true},
		{"var target + valueVar", ConditionSpec{Op: "prefix", Var: "modelName", ValueVar: "makeName"}, nil, true},
	}
	for _, tc := range cases {
		if got := EvalCondition(tc.cond, tc.cur, nil, lookup); got != tc.want {
			t.Errorf("%s: EvalCondition = %v, want %v", tc.name, got, tc.want)
		}
	}
	if EvalCondition(ConditionSpec{Op: "prefix", ValueVar: "makeName"}, "Fender", nil, nil) {
		t.Error("nil varLookup must not match a valueVar prefix")
	}
}
