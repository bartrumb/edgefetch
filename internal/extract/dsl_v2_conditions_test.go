package extract

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2ConditionOpsSchemaAndCompilerAgree keeps DSL_V2_CONDITION_OPS and the P3 bounds in the JS schema
// generator in lockstep with dsl.ValidConditionOp and the Go constants.
func TestDSLV2ConditionOpsSchemaAndCompilerAgree(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	m := regexp.MustCompile(`(?s)DSL_V2_CONDITION_OPS = new Set\(\[(.*?)\]\)`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("DSL_V2_CONDITION_OPS not found")
	}
	ops := regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(m[1], -1)
	if len(ops) != 20 {
		t.Fatalf("expected 20 JS condition ops, got %d", len(ops))
	}
	for _, q := range ops {
		if !dsl.ValidConditionOp(string(q[1])) {
			t.Errorf("Go rejects JS condition op %q", q[1])
		}
	}
	for name, want := range map[string]int{
		"DSL_V2_CONDITION_MAX_DEPTH":       dsl.MaxConditionDepth,
		"DSL_V2_CONDITION_MAX_LEAVES":      dsl.MaxConditionLeaves,
		"DSL_V2_CONDITION_MAX_REGEX_BYTES": dsl.MaxConditionRegexBytes,
	} {
		re := regexp.MustCompile(name + ` = (\d+);`)
		mm := re.FindSubmatch(raw)
		if mm == nil || string(mm[1]) != strconv.Itoa(want) {
			t.Errorf("%s in JS = %q, Go = %d", name, mm, want)
		}
	}
}

func TestValidateDSLV2ConditionsGo(t *testing.T) {
	one := 1.0
	base := func() dsl.Spec {
		return dsl.Spec{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{TitleTemplate: "T"}}
	}
	good := base()
	good.Guard = &dsl.GuardSpec{RejectWhen: []dsl.ConditionSpec{{Field: "type", Op: "matches", Value: "/problems/"}}}
	good.Variants = []dsl.VariantSpec{{When: dsl.ShapePredicate{Condition: &dsl.ConditionSpec{Field: "r", Op: "lenEq", Num: &one}}, Spec: base()}}
	if err := validateDSLV2SpecGo("t", good, 0); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}
	badGuardVar := base()
	badGuardVar.Guard = &dsl.GuardSpec{RequireWhen: []dsl.ConditionSpec{{Var: "x", Op: "truthy"}}}
	badVariantRegex := base()
	badVariantRegex.Variants = []dsl.VariantSpec{{When: dsl.ShapePredicate{Condition: &dsl.ConditionSpec{Field: "a", Op: "matches", Value: "("}}, Spec: base()}}
	badFilterOp := base()
	badFilterOp.Collections = map[string]dsl.CollectionPipelineSpec{"c": {ArrayPath: "a", Filter: &dsl.FilterSpec{All: []dsl.ConditionSpec{{Field: "a", Op: "between"}}}}}
	for name, s := range map[string]dsl.Spec{"guard var": badGuardVar, "variant regex": badVariantRegex, "filter op": badFilterOp} {
		if err := validateDSLV2SpecGo("t", s, 0); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
