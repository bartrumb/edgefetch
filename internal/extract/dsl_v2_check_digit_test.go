package extract

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2CheckDigitSchemaAndCompilerAgree pins the PRIMITIVES-RFC P8 enums in the JS schema generator to
// what dsl.ValidateScalarStep accepts, in both directions.
func TestDSLV2CheckDigitSchemaAndCompilerAgree(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	if !containsStr(scalarJSSetEntries(t, src, `export const DSL_V2_STEP_OPS = new Set\(\[([^\]]*)\]\)`), "checkDigit") {
		t.Error("JS DSL_V2_STEP_OPS is missing checkDigit")
	}
	schemes := scalarJSSetEntries(t, src, `export const DSL_V2_CHECK_DIGIT_SCHEMES = new Set\(\[([^\]]*)\]\)`)
	for _, s := range schemes {
		if !dsl.ValidCheckDigitScheme(s) {
			t.Errorf("JS checkDigit scheme %q rejected by Go", s)
		}
	}
	for _, s := range []string{"gtin", "isbn10", "isbn13", "issn", "luhn"} {
		if !containsStr(schemes, s) {
			t.Errorf("Go checkDigit scheme %q missing from JS", s)
		}
	}
	if dsl.ValidCheckDigitScheme("upc") {
		t.Error("Go accepts a checkDigit scheme outside the JS enum")
	}
	for _, n := range scalarJSSetEntries(t, src, `export const DSL_V2_CHECK_DIGIT_NORMALIZE = new Set\(\[([^\]]*)\]\)`) {
		if err := dsl.ValidateScalarStep(dsl.StepSpec{Op: "checkDigit", Scheme: "gtin", Normalize: n}); err != nil {
			t.Errorf("JS checkDigit normalize %q rejected by Go: %v", n, err)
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
