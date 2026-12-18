package extract

import (
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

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
