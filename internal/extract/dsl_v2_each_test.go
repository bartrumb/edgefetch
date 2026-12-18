package extract

import (
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func TestValidateDSLV2EachGo(t *testing.T) {
	base := func(v dsl.VarSpec) dsl.Spec {
		return dsl.Spec{
			Source: dsl.SourceSpec{Kind: "json"},
			Vars:   map[string]dsl.VarSpec{"x": v},
			Emit:   dsl.EmitSpec{TitleTemplate: "T"},
		}
	}
	good := base(dsl.VarSpec{Paths: []string{"a"}, Join: ", ", Each: &dsl.VarSpec{Template: "{n}"}, Dedupe: &dsl.EachDedupe{IgnoreCase: true}})
	if err := validateDSLV2SpecGo("t", good, 0); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}
	tooManySteps := make([]dsl.StepSpec, dsl.MaxPipelineSteps+1)
	for i := range tooManySteps {
		tooManySteps[i].Op = "trim"
	}
	for name, v := range map[string]dsl.VarSpec{
		"dedupe without each":   {Paths: []string{"a"}, Dedupe: &dsl.EachDedupe{}},
		"each without selector": {Template: "{a}", Each: &dsl.VarSpec{Paths: []string{"b"}}},
		"each with subField":    {Paths: []string{"a"}, SubField: "b", Each: &dsl.VarSpec{Paths: []string{"b"}}},
		"page selector inside":  {Paths: []string{"a"}, Each: &dsl.VarSpec{CSSText: []string{"h1"}}},
		"depth 3":               {Paths: []string{"a"}, Each: &dsl.VarSpec{Paths: []string{"b"}, Each: &dsl.VarSpec{Paths: []string{"c"}, Each: &dsl.VarSpec{Paths: []string{"d"}}}}},
		"bad inner step op":     {Paths: []string{"a"}, Each: &dsl.VarSpec{Paths: []string{"b"}, Steps: []dsl.StepSpec{{Op: "nope"}}}},
		"too many inner steps":  {Paths: []string{"a"}, Each: &dsl.VarSpec{Paths: []string{"b"}, Steps: tooManySteps}},
	} {
		if err := validateDSLV2SpecGo("t", base(v), 0); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
