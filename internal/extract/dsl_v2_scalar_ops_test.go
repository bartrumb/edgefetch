package extract

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func scalarJSONTagNames(t reflect.Type) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		if name := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]; name != "" && name != "-" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// scalarJSSetEntries returns the sorted quoted entries of the first `re` match (group 1) in the schema generator.
func scalarJSSetEntries(t *testing.T, src []byte, re string) []string {
	t.Helper()
	m := regexp.MustCompile(re).FindSubmatch(src)
	if m == nil {
		t.Fatalf("pattern %q not found in adapter-schema-and-docs.mjs", re)
	}
	var out []string
	for _, q := range regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(m[1], -1) {
		out = append(out, string(q[1]))
	}
	sort.Strings(out)
	return out
}

// TestDSLV2ScalarOpsSchemaAndCompilerAgree keeps the JS schema generator and the Go compiler in lockstep for the
// PRIMITIVES-RFC P2 scalar ops: step op names, step / pagination keys, enums and numeric bounds.
func TestDSLV2ScalarOpsSchemaAndCompilerAgree(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	// 1. Every JS step op is accepted by the Go compiler, and the P2 ops are present.
	jsOps := scalarJSSetEntries(t, src, `export const DSL_V2_STEP_OPS = new Set\(\[([^\]]*)\]\)`)
	for _, op := range jsOps {
		err := validateDSLV2VarGo("t", dsl.VarSpec{Steps: []dsl.StepSpec{p2MinimalStep(op)}})
		if err != nil && strings.Contains(err.Error(), "unsupported") {
			t.Errorf("JS step op %q is unsupported by the Go compiler", op)
		}
	}
	for _, op := range []string{"regex", "math", "joinNonEmpty", "urlEncode", "urlDecode"} {
		if !containsStr(jsOps, op) {
			t.Errorf("JS DSL_V2_STEP_OPS is missing %q", op)
		}
	}
	// 2. Step and pagination keys equal the Go json tags; varSpec has lenOf.
	for _, c := range []struct {
		re string
		ty reflect.Type
	}{
		{`\n  step: new Set\(\[([^\]]*)\]\)`, reflect.TypeOf(dsl.StepSpec{})},
		{`\n  pagination: new Set\(\[([^\]]*)\]\)`, reflect.TypeOf(dsl.PaginationSpec{})},
	} {
		js := scalarJSSetEntries(t, src, c.re)
		goKeys := scalarJSONTagNames(c.ty)
		if strings.Join(js, ",") != strings.Join(goKeys, ",") {
			t.Errorf("%s: JS keys %v != Go json tags %v", c.ty.Name(), js, goKeys)
		}
	}
	if !containsStr(scalarJSSetEntries(t, src, `\n  varSpec: new Set\(\[([^\]]*)\]\)`), "lenOf") {
		t.Error("JS varSpec keys are missing lenOf")
	}
	// 3. Enums agree with what ValidateScalarStep accepts.
	for _, fn := range scalarJSSetEntries(t, src, `export const DSL_V2_MATH_FNS = new Set\(\[([^\]]*)\]\)`) {
		if err := dsl.ValidateScalarStep(dsl.StepSpec{Op: "math", Fn: fn}); err != nil {
			t.Errorf("JS math fn %q rejected by Go: %v", fn, err)
		}
	}
	for _, m := range scalarJSSetEntries(t, src, `export const DSL_V2_REGEX_MODES = new Set\(\[([^\]]*)\]\)`) {
		if err := dsl.ValidateScalarStep(dsl.StepSpec{Op: "regex", Pattern: "a", Mode: m}); err != nil {
			t.Errorf("JS regex mode %q rejected by Go: %v", m, err)
		}
	}
	for _, m := range scalarJSSetEntries(t, src, `export const DSL_V2_URL_ESCAPE_MODES = new Set\(\[([^\]]*)\]\)`) {
		if err := dsl.ValidateScalarStep(dsl.StepSpec{Op: "urlEncode", Mode: m}); err != nil {
			t.Errorf("JS url mode %q rejected by Go: %v", m, err)
		}
	}
	if dsl.ValidateScalarStep(dsl.StepSpec{Op: "math", Fn: "pow"}) == nil || dsl.ValidateScalarStep(dsl.StepSpec{Op: "regex", Pattern: "a", Mode: "split"}) == nil {
		t.Error("Go accepts a math fn / regex mode outside the JS enums")
	}
	// 4. Numeric bounds agree.
	limits := map[string]int{
		"regexPatternBytes":  dsl.MaxRegexPatternBytes,
		"regexToBytes":       dsl.MaxRegexToBytes,
		"mathArgs":           dsl.MaxMathArgs,
		"mathDecimals":       dsl.MaxMathDecimals,
		"joinNonEmptyValues": dsl.MaxJoinNonEmptyValues,
		"argBytes":           dsl.MaxScalarArgBytes,
		"sepBytes":           dsl.MaxScalarSepBytes,
		"treeTextDepth":      dsl.MaxTreeTextDepth,
		"treeTextKeyBytes":   dsl.MaxTreeTextKeyBytes,
	}
	block := regexp.MustCompile(`DSL_V2_SCALAR_LIMITS = \{([^}]*)\}`).FindSubmatch(src)
	if block == nil {
		t.Fatal("DSL_V2_SCALAR_LIMITS not found")
	}
	for _, m := range regexp.MustCompile(`(\w+):\s*(\d+)`).FindAllSubmatch(block[1], -1) {
		want, ok := limits[string(m[1])]
		got, _ := strconv.Atoi(string(m[2]))
		if !ok || got != want {
			t.Errorf("DSL_V2_SCALAR_LIMITS.%s = %d, Go = %d (known=%v)", m[1], got, want, ok)
		}
		delete(limits, string(m[1]))
	}
	if len(limits) > 0 {
		t.Errorf("JS DSL_V2_SCALAR_LIMITS is missing %v", limits)
	}
}

// TestValidateDSLV2ScalarOps: the Go compiler enforces the P2 bounds (bad specs never reach the runtime).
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

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
