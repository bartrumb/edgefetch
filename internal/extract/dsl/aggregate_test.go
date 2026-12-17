package dsl

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
)

// TestEvalAggregate covers the PRIMITIVES-RFC P9 `max` / `min` list aggregation for every `type`.
func TestEvalAggregate(t *testing.T) {
	num := func(s string) any { return json.Number(s) }
	cases := []struct {
		name string
		op   string
		typ  string
		in   any
		want string
	}{
		{"str default", "max", "", []any{"b", "c", "a"}, "c"},
		{"str min", "min", "str", []any{"b", "c", "a"}, "a"},
		{"str bytewise", "max", "str", []any{"10", "9"}, "9"},
		{"num", "max", "num", []any{"10", "9", num("2.5")}, "10"},
		{"num min negative", "min", "num", []any{"3", "-4", 0.5}, "-4"},
		{"num skips non-numbers", "max", "num", []any{"x", "7", "NaN", "Inf"}, "7"},
		{"date", "max", "date", []any{"2026-01-02", "2025-12-31T23:59:59Z", "Tue, 02 Sep 2026 10:00:00 GMT"}, "Tue, 02 Sep 2026 10:00:00 GMT"},
		{"date min skips junk", "min", "date", []any{"junk", "2026-01-02", "2026-01-01"}, "2026-01-01"},
		{"version", "max", "version", []any{"1.10.0", "1.9.0", "1.10.0-rc.1", "latest"}, "1.10.0"},
		{"version min", "min", "version", []any{"1.10.0", "1.9.0", "1.10.0-rc.1"}, "1.9.0"},
		{"semverCore numeric", "max", "semverCore", []any{"15.4.1", "15.10.0", "15.9.9-rc.1"}, "15.10.0"},
		{"semverCore stable over pre", "max", "semverCore", []any{"2.0.0", "2.0.0-rc.1"}, "2.0.0"},
		{"semverCore parsed over unparsed", "max", "semverCore", []any{"zzz", "0.0.1"}, "0.0.1"},
		{"semverCore unparsed bytewise", "max", "semverCore", []any{"abc", "abd"}, "abd"},
		{"semverCore rc tags bytewise", "max", "semverCore", []any{"1.0.0-rc.2", "1.0.0-rc.10"}, "1.0.0-rc.2"},
		{"semverCore v prefix tie-break", "max", "semverCore", []any{"v1.2.0", "1.2.0"}, "v1.2.0"},
		{"semverCore missing segment is 0", "max", "semverCore", []any{"1.2", "1.2.0"}, "1.2.0"},
		{"semverCore seven segments unparsed", "max", "semverCore", []any{"1.2.0.0.0.0.1", "1.0"}, "1.0"},
		{"semverCore min", "min", "semverCore", []any{"1.0.0", "1.0.0-beta", "0.9"}, "0.9"},
		{"semverCore int64 overflow unparsed", "max", "semverCore", []any{"99999999999999999999.0", "1.0"}, "1.0"},
		{"scalar is a one-element list", "max", "semverCore", " 1.0.0 ", "1.0.0"},
		{"string slice", "max", "num", []string{"1", "3", "2"}, "3"},
		{"skips blanks objects arrays nulls", "max", "str", []any{"", " ", nil, map[string]any{"a": "z"}, []any{"z"}, "m"}, "m"},
		{"numbers and bools as text", "max", "str", []any{num("5"), true, false}, "true"},
		{"nil", "max", "num", nil, ""},
		{"empty", "max", "str", []any{}, ""},
		{"ties keep first num", "max", "num", []any{"1.0", "1", "1.00"}, "1.0"},
		{"ties keep first version", "max", "version", []any{"v1.0", "1.0.0"}, "v1.0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EvalAggregate(c.in, StepSpec{Op: c.op, Type: c.typ}); got != c.want {
				t.Fatalf("EvalAggregate(%v, %s %s) = %q, want %q", c.in, c.op, c.typ, got, c.want)
			}
		})
	}
}

// TestEvalAggregateBound checks that a step reads at most MaxAggregateItems elements.
func TestEvalAggregateBound(t *testing.T) {
	in := make([]any, MaxAggregateItems+1)
	for i := range in {
		in[i] = "1"
	}
	in[MaxAggregateItems] = "9"
	if got := EvalAggregate(in, StepSpec{Op: "max", Type: "num"}); got != "1" {
		t.Fatalf("element past MaxAggregateItems was read: %q", got)
	}
}

// TestSemverCoreParse pins the semverCore grammar.
func TestSemverCoreParse(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		core []int64
		pre  bool
	}{
		{"1.2.3", true, []int64{1, 2, 3}, false},
		{"v2", true, []int64{2}, false},
		{"V2.0", true, []int64{2, 0}, false},
		{"vv2", false, nil, false},
		{"2024.11.15.1", true, []int64{2024, 11, 15, 1}, false},
		{"1.2.3.4.5.6", true, []int64{1, 2, 3, 4, 5, 6}, false},
		{"1.2.3.4.5.6.7", false, nil, false},
		{"1.0.0-rc.1", true, []int64{1, 0, 0}, true},
		{"1.0.0+build.rc.1", true, []int64{1, 0, 0}, true},
		{"2.0.0.beta2", false, nil, true},
		{"3.1-dev", true, []int64{3, 1}, true},
		{"1.0.0a1", false, nil, false},
		{"1.0-rcx", true, []int64{1, 0}, false},
		{"2.6.0rc1", false, nil, false},
		{"1..2", false, nil, false},
		{"1.2.", false, nil, false},
		{"", false, nil, false},
		{"-1", false, nil, false},
		{" 1.0 ", true, []int64{1, 0}, false},
		{"１.０", false, nil, false},
		{"SNAPSHOT", false, nil, true},
	}
	for _, c := range cases {
		k := parseSemverCore(c.in)
		if k.ok != c.ok || k.pre != c.pre || (c.ok && !equalInt64s(k.core, c.core)) {
			t.Errorf("parseSemverCore(%q) = ok %v core %v pre %v, want ok %v core %v pre %v", c.in, k.ok, k.core, k.pre, c.ok, c.core, c.pre)
		}
		if IsSemverCorePrerelease(c.in) != c.pre {
			t.Errorf("IsSemverCorePrerelease(%q) != %v", c.in, c.pre)
		}
	}
}

func equalInt64s(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// aggregateTestPool mixes parsed and unparsed versions, pre-releases, prefixes, ties and non-versions.
var aggregateTestPool = []string{
	"1.0.0", "v1.0.0", "V1.0.0", "1.0", "1", "1.0.0.0", "1.2.3.4.5.6", "1.2.3.4.5.6.7", "2.0.0-rc.1", "2.0.0-rc.10",
	"2.0.0-rc.2", "2.0.0-beta", "2.0.0.beta2", "3.1-dev", "1.0.0a1", "2.6.0rc1", "10.0.0", "9.99.99", "0.0.1",
	"1.0.0+build.5", "1.0.0-preview.3", "6.0.0-SNAPSHOT", "1.0.0-post1", "not-a-version", "0x10", "2024.11.15.1",
	"7", "-3", "2.5", "1e3", "2026-01-02", "2025-12-31T10:00:00Z", "latest", "a", "B", "",
}

// TestAggregateProperties checks, for every type, that max/min ignore element order, return an element that
// qualifies, and bound every other qualifying element.
func TestAggregateProperties(t *testing.T) {
	r := rand.New(rand.NewSource(9))
	for _, typ := range AggregateTypes() {
		for iter := 0; iter < 300; iter++ {
			n := 1 + r.Intn(10)
			in := make([]any, n)
			for i := range in {
				in[i] = aggregateTestPool[r.Intn(len(aggregateTestPool))]
			}
			for _, op := range []string{"max", "min"} {
				st := StepSpec{Op: op, Type: typ}
				got := EvalAggregate(in, st)
				checkAggregateResult(t, in, st, got)
				perm := append([]any(nil), in...)
				r.Shuffle(len(perm), func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })
				if got2 := EvalAggregate(perm, st); typ != "str" && typ != "semverCore" {
					// num/date/version ties keep the first element, so only the order key is permutation-invariant.
					if !aggregateTie(got, got2, typ) {
						t.Fatalf("%s %s: %v -> %q, permuted %v -> %q", op, typ, in, got, perm, got2)
					}
				} else if got2 != got {
					t.Fatalf("%s %s is not permutation-invariant: %v -> %q, %v -> %q", op, typ, in, got, perm, got2)
				}
			}
		}
	}
}

func aggregateTie(a, b, typ string) bool {
	if a == "" || b == "" {
		return a == b
	}
	ca, okA := aggregateKey(a, typ)
	cb, okB := aggregateKey(b, typ)
	return okA && okB && compareAggregateCandidates(ca, cb, typ) == 0
}

func aggregateKey(s, typ string) (aggregateCandidate, bool) {
	c := aggregateCandidate{text: strings.TrimSpace(s)}
	switch typ {
	case "num":
		f, ok := ValueToFloat(s)
		c.num = f
		return c, ok
	case "date":
		tm, ok := ParseNormalizedDate(s, nil, "")
		if ok {
			c.num = float64(tm.UnixMilli())
		}
		return c, ok
	case "version":
		c.ver = ParseVersion(c.text)
		return c, c.ver.OK
	case "semverCore":
		c.core = parseSemverCore(c.text)
	}
	return c, c.text != ""
}

func checkAggregateResult(t *testing.T, in []any, st StepSpec, got string) {
	t.Helper()
	var qualifying []aggregateCandidate
	for _, el := range in {
		if c, ok := aggregateKey(el.(string), st.Type); ok {
			qualifying = append(qualifying, c)
		}
	}
	if len(qualifying) == 0 {
		if got != "" {
			t.Fatalf("%s %s %v = %q, want \"\" (nothing qualifies)", st.Op, st.Type, in, got)
		}
		return
	}
	best, ok := aggregateKey(got, st.Type)
	if !ok {
		t.Fatalf("%s %s %v = %q, which does not qualify", st.Op, st.Type, in, got)
	}
	found := false
	for _, c := range qualifying {
		if c.text == best.text {
			found = true
		}
		cmp := compareAggregateCandidates(best, c, st.Type)
		if (st.Op == "max" && cmp < 0) || (st.Op == "min" && cmp > 0) {
			t.Fatalf("%s %s %v = %q, but %q is beyond it", st.Op, st.Type, in, got, c.text)
		}
	}
	if !found {
		t.Fatalf("%s %s %v = %q, not an input element", st.Op, st.Type, in, got)
	}
}

// TestAggregateStepsInSpec runs `max` / `min` through Execute: a `paths` list, a `[*]` fan-out, an `each` var
// (with its element filter), the result of `split`, and the stable-first coalesce the libraries-io route uses.
func TestAggregateStepsInSpec(t *testing.T) {
	pre := SemverCorePrereleasePattern()
	specJSON := `{
		"source": {"kind": "json"},
		"vars": {
			"maxList": {"paths": ["nums"], "steps": [{"op": "max", "type": "num"}]},
			"minFan": {"paths": ["versions[*].number"], "steps": [{"op": "min", "type": "version"}]},
			"stable": {"paths": ["versions"], "each": {"paths": ["number"], "steps": [{"op": "when", "when": {"op": "matches", "value": ` + jsonString(pre) + `, "not": true}}]}, "steps": [{"op": "max", "type": "semverCore"}]},
			"any": {"paths": ["versions"], "each": {"paths": ["number"]}, "steps": [{"op": "max", "type": "semverCore"}]},
			"union": {"template": "{latest}\n{any}", "steps": [{"op": "split", "sep": "\n"}, {"op": "max", "type": "semverCore"}]},
			"latest": {"paths": ["latest"]},
			"pick": {"coalesceVars": ["stable", "union"]}
		},
		"emit": {"titleTemplate": "{maxList}|{minFan}|{stable}|{any}|{union}|{pick}"}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
		t.Fatal(err)
	}
	run := func(body string) string {
		doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatalf("Execute failed for %s", body)
		}
		return doc.Title
	}
	got := run(`{"nums": [3, "11", 2.5, "x"], "latest": "16.0.0-canary.3",
		"versions": [{"number": "15.4.1"}, {"number": "15.10.0"}, {"number": "16.0.0-canary.3"}, {"number": " 15.9.9-rc.1 "}]}`)
	if want := "11|15.4.1|15.10.0|16.0.0-canary.3|16.0.0-canary.3|15.10.0"; got != want {
		t.Fatalf("title = %q, want %q", got, want)
	}
	got = run(`{"nums": [], "latest": "3.0.0-alpha.2", "versions": [{"number": "v3.0.0-alpha.1"}]}`)
	// No stable version: the union's max wins; equal cores and both pre-release, so the bytewise tie-break.
	if want := "|v3.0.0-alpha.1||v3.0.0-alpha.1|v3.0.0-alpha.1|v3.0.0-alpha.1"; got != want {
		t.Fatalf("title = %q, want %q", got, want)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestValidateAggregate covers the `type` and `join` / `itemWrap` rules.
func TestValidateAggregate(t *testing.T) {
	if r := ValidateAggregateStep(StepSpec{Op: "max"}); r != "" {
		t.Fatal(r)
	}
	for _, typ := range AggregateTypes() {
		if r := ValidateAggregateStep(StepSpec{Op: "min", Type: typ}); r != "" {
			t.Fatalf("%s: %s", typ, r)
		}
	}
	if r := ValidateAggregateStep(StepSpec{Op: "max", Type: "bool"}); r != AggregateErrType {
		t.Fatalf("bool type: %q", r)
	}
	if r := ValidateAggregateStep(StepSpec{Op: "trim", Type: "str"}); r != AggregateErrTypeOnly {
		t.Fatalf("type on trim: %q", r)
	}
	if r := ValidateAggregateVar(VarSpec{Join: ", ", Steps: []StepSpec{{Op: "max"}}}); r != AggregateErrJoin {
		t.Fatalf("join: %q", r)
	}
	if r := ValidateAggregateVar(VarSpec{Join: ", ", Steps: []StepSpec{{Op: "trim"}, {Op: "max"}}}); r != "" {
		t.Fatalf("later max with join: %q", r)
	}
}

// FuzzDSLAggregate checks the semverCore total order (antisymmetric, transitive, ties only on equal text) and
// that max / min of every type return one of the trimmed inputs regardless of element order.
func FuzzDSLAggregate(f *testing.F) {
	for _, seed := range [][3]string{
		{"1.0.0", "1.0.0-rc.1", "v1.0.0"},
		{"15.10.0", "15.9.9", "15.10.0-canary.1"},
		{"1.2.3.4.5.6.7", "1.2", "x"},
		{"2.6.0rc1", "2.6.0.dev1", "2.6.0-rc.1"},
		{"", " ", "v"},
		{"99999999999999999999", "1", "-1"},
		{"2026-01-02", "7", "1e3"},
		{"vV1.0", "Vv1.0", " v1.0"},
	} {
		f.Add(seed[0], seed[1], seed[2])
	}
	f.Fuzz(func(t *testing.T, a, b, c string) {
		vals := []string{a, b, c}
		for _, x := range vals {
			for _, y := range vals {
				xy, yx := CompareSemverCore(x, y), CompareSemverCore(y, x)
				if xy != -yx {
					t.Fatalf("not antisymmetric: %q vs %q: %d, %d", x, y, xy, yx)
				}
				if xy == 0 && x != y {
					t.Fatalf("tie on different text %q, %q", x, y)
				}
				for _, z := range vals {
					if xy > 0 && CompareSemverCore(y, z) > 0 && CompareSemverCore(x, z) <= 0 {
						t.Fatalf("not transitive: %q > %q > %q", x, y, z)
					}
				}
			}
		}
		perms := [][]any{{a, b, c}, {c, a, b}, {b, c, a}, {c, b, a}}
		for _, typ := range AggregateTypes() {
			for _, op := range []string{"max", "min"} {
				st := StepSpec{Op: op, Type: typ}
				first := EvalAggregate(perms[0], st)
				if first != "" && first != strings.TrimSpace(a) && first != strings.TrimSpace(b) && first != strings.TrimSpace(c) {
					t.Fatalf("%s %s returned %q, not an input", op, typ, first)
				}
				for _, p := range perms[1:] {
					got := EvalAggregate(p, st)
					if (got == "") != (first == "") {
						t.Fatalf("%s %s: emptiness depends on order: %q vs %q", op, typ, first, got)
					}
					if (typ == "semverCore" || typ == "str") && got != first {
						t.Fatalf("%s %s not permutation-invariant: %q vs %q", op, typ, first, got)
					}
				}
			}
		}
	})
}
