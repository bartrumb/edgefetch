package dsl

import (
	"encoding/json"
	"testing"
)

// FuzzDSLConditions drives the P3 ConditionSpec surface (leaf ops incl. matches/len*, valueVar, not, all/any
// nesting) with arbitrary condition JSON and payloads. Invariants: no panic, validation never accepts a tree
// over the depth/leaf caps, and evaluation of any decoded tree (valid or not) terminates and fails closed past
// MaxConditionDepth.
func FuzzDSLConditions(f *testing.F) {
	seeds := []struct{ cond, body string }{
		{`{"field":"a","op":"matches","value":"^x+$"}`, `{"a":"xxx"}`},
		{`{"field":"a","op":"matches","value":"(a+)+$","ignoreCase":true}`, `{"a":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab"}`},
		{`{"field":"r","op":"lenEq","num":1}`, `{"r":[1]}`},
		{`{"field":"r","op":"lenGte","value":"2"}`, `{"r":{"a":1,"b":2}}`},
		{`{"field":"a","op":"equals","valueVar":"v"}`, `{"a":"x"}`},
		{`{"not":true,"any":[{"field":"a","op":"exists"},{"all":[{"field":"b","op":"truthy"}]}]}`, `{"b":true}`},
		{`{"all":[{"all":[{"all":[{"all":[{"field":"a","op":"exists"}]}]}]}]}`, `{"a":1}`},
		{`{"field":"0.x","op":"gt","valueVar":"v"}`, `[{"x":5}]`},
		{`{"field":"error","op":"truthy","fieldTypes":["string","array","object","bool"]}`, `{"error":42}`},
		{`{"field":"e","op":"truthy","fieldTypes":["number"],"not":true}`, `{"e":"x"}`},
	}
	for _, s := range seeds {
		f.Add(s.cond, s.body, "3")
	}
	f.Fuzz(func(t *testing.T, condJSON, body, varVal string) {
		if len(condJSON) > 1<<12 || len(body) > 1<<16 || len(varVal) > 256 {
			return
		}
		var c ConditionSpec
		if err := json.Unmarshal([]byte(condJSON), &c); err != nil {
			return
		}
		var root any
		_ = json.Unmarshal([]byte(body), &root)
		lookup := func(string) string { return varVal }

		if err := ValidateConditionTree(c, true); err == nil {
			d, leaves := conditionShape(c, 0)
			if d > MaxConditionDepth || leaves > MaxConditionLeaves {
				t.Fatalf("validator accepted depth=%d leaves=%d", d, leaves)
			}
			if !isConditionGroup(c) && len(c.FieldTypes) > MaxPathTypes {
				t.Fatalf("validator accepted %d fieldTypes (max %d)", len(c.FieldTypes), MaxPathTypes)
			}
		}
		// P3 `fieldTypes`: a leaf whose field value has an unlisted JSON type never holds (before `not`).
		if !isConditionGroup(c) && len(c.FieldTypes) > 0 && c.Var == "" && c.Field != "" {
			if !jsonTypeListed(GetByDotPath(root, c.Field), c.FieldTypes) && !c.CaseInsensitive && evalConditionLeaf(c, root, root, lookup) {
				t.Fatalf("fieldTypes leaf held for an unlisted type: %s on %s", condJSON, body)
			}
		}
		_ = evalConditionAny(c, root, root, lookup, 0)
		if m, ok := root.(map[string]any); ok {
			_ = EvalCondition(c, nil, m, lookup)
		}
		g := &GuardSpec{RejectWhen: []ConditionSpec{c}, RequireWhen: []ConditionSpec{c}}
		if m, ok := root.(map[string]any); ok {
			_ = evalPostParseGuard(m, g)
		}
	})
}

// conditionShape returns the max group depth and leaf count of a tree, stopping early on absurd sizes.
func conditionShape(c ConditionSpec, depth int) (int, int) {
	if depth > 64 {
		return depth, 0
	}
	if !isConditionGroup(c) {
		return depth, 1
	}
	maxD, leaves := depth, 0
	for _, ch := range append(append([]ConditionSpec{}, c.All...), c.Any...) {
		d, l := conditionShape(ch, depth+1)
		if d > maxD {
			maxD = d
		}
		leaves += l
	}
	return maxD, leaves
}
