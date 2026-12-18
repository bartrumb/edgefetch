package extract

import (
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func TestDSLV2CheckDigitOptions(t *testing.T) {
	for _, scheme := range []string{"gtin", "isbn10", "isbn13", "issn", "luhn"} {
		if err := dsl.ValidateScalarStep(dsl.StepSpec{Op: "checkDigit", Scheme: scheme}); err != nil {
			t.Errorf("checkDigit scheme %q rejected: %v", scheme, err)
		}
	}
	bad := []dsl.StepSpec{
		{Op: "checkDigit"},
		{Op: "checkDigit", Scheme: "upc"},
		{Op: "checkDigit", Scheme: "isbn13", Normalize: "gtin14"},
		{Op: "checkDigit", Scheme: "gtin", Normalize: "gtin13"},
		{Op: "regex", Pattern: "a", Scheme: "gtin"},
	}
	for i, st := range bad {
		if err := validateDSLV2VarGo("t", dsl.VarSpec{Steps: []dsl.StepSpec{st}}); err == nil {
			t.Errorf("bad checkDigit step %d accepted: %+v", i, st)
		}
	}
}
