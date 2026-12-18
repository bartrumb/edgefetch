package extract

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func TestDSLV2ScalarOpOptions(t *testing.T) {
	for _, op := range []string{"regex", "math", "joinNonEmpty", "urlEncode", "urlDecode", "checkDigit"} {
		if err := validateDSLV2VarGo("t", dsl.VarSpec{Steps: []dsl.StepSpec{p2MinimalStep(op)}}); err != nil {
			t.Errorf("step op %q rejected: %v", op, err)
		}
	}
	if dsl.ValidateScalarStep(dsl.StepSpec{Op: "math", Fn: "pow"}) == nil || dsl.ValidateScalarStep(dsl.StepSpec{Op: "regex", Pattern: "a", Mode: "split"}) == nil {
		t.Error("Go accepts an unknown math fn or regex mode")
	}
}

// TestValidateDSLV2ScalarOps: the Go compiler enforces the bounds (bad specs never reach the runtime).
func TestValidateDSLV2ScalarOps(t *testing.T) {
	bad := []dsl.VarSpec{
		{Steps: []dsl.StepSpec{{Op: "regex", Pattern: "(?=x)"}}},
		{Steps: []dsl.StepSpec{{Op: "regex", Pattern: "(a)", Mode: "capture", Group: 3}}},
		{Steps: []dsl.StepSpec{{Op: "math", Fn: "exp"}}},
		{Steps: []dsl.StepSpec{{Op: "joinNonEmpty"}}},
		{Steps: []dsl.StepSpec{{Op: "urlDecode", Mode: "fragment"}}},
		{LenOf: "items", Paths: []string{"items"}},
		{LenOf: strings.Repeat("a", 257)},
	}
	for i, v := range bad {
		if err := validateDSLV2VarGo("t", v); err == nil {
			t.Errorf("bad var %d accepted: %+v", i, v)
		}
	}
	spec := dsl.Spec{Source: dsl.SourceSpec{Kind: "json"}, Emit: dsl.EmitSpec{TitleTemplate: "T", Pagination: &dsl.PaginationSpec{TotalVar: "n", TotalPath: "total"}}}
	if err := validateDSLV2SpecGo("t", spec, 0); err == nil {
		t.Error("totalVar with totalPath accepted")
	}
	spec.Emit.Pagination.TotalPath = ""
	if err := validateDSLV2SpecGo("t", spec, 0); err != nil {
		t.Errorf("totalVar rejected: %v", err)
	}
}

func p2MinimalStep(op string) dsl.StepSpec {
	switch op {
	case "regex":
		return dsl.StepSpec{Op: op, Pattern: "a"}
	case "math":
		return dsl.StepSpec{Op: op, Fn: "max"}
	case "joinNonEmpty":
		return dsl.StepSpec{Op: op, Values: []string{"{a}"}}
	case "checkDigit":
		return dsl.StepSpec{Op: op, Scheme: "gtin"}
	}
	return dsl.StepSpec{Op: op}
}
