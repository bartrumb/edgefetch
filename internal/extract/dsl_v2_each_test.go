package extract

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func jsQuotedList(t *testing.T, raw []byte, pattern string) []string {
	t.Helper()
	m := regexp.MustCompile(pattern).FindSubmatch(raw)
	if m == nil {
		t.Fatalf("pattern %q not found in schema generator", pattern)
	}
	var out []string
	for _, q := range regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(m[1], -1) {
		out = append(out, string(q[1]))
	}
	sort.Strings(out)
	return out
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// TestDSLV2EachSchemaAndCompilerAgree keeps the P4 `each` rule lists in the hub schema generator
// (validateEachSpecV2) in lockstep with dsl.ValidateEachSpec.
func TestDSLV2EachSchemaAndCompilerAgree(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	for _, c := range []struct {
		name    string
		pattern string
		goList  []string
	}{
		{"value formats", `(?s)DSL_V2_EACH_VALUE_FORMATS = new Set\(\[(.*?)\]\)`, dsl.EachValueFormats()},
		{"raw step ops", `(?s)DSL_V2_EACH_RAW_STEP_OPS = new Set\(\[(.*?)\]\)`, dsl.EachRawStepOps()},
		{"page-scoped keys", `(?s)DSL_V2_EACH_PAGE_SCOPED_KEYS = \[(.*?)\];`, dsl.EachPageScopedKeys()},
		{"conflict keys", `(?s)DSL_V2_EACH_CONFLICT_KEYS = \[(.*?)\];`, dsl.EachConflictKeys()},
	} {
		js := jsQuotedList(t, raw, c.pattern)
		goL := sortedCopy(c.goList)
		if strings.Join(js, ",") != strings.Join(goL, ",") {
			t.Errorf("%s differ:\n  JS: %v\n  Go: %v", c.name, js, goL)
		}
	}
	mm := regexp.MustCompile(`DSL_V2_EACH_MAX_DEPTH = (\d+);`).FindSubmatch(raw)
	if mm == nil || string(mm[1]) != strconv.Itoa(dsl.MaxEachDepth) {
		t.Errorf("DSL_V2_EACH_MAX_DEPTH in JS = %q, Go = %d", mm, dsl.MaxEachDepth)
	}
	for _, k := range []string{"'each'", "'dedupe'", "eachDedupe: new Set(['ignoreCase'])"} {
		if !strings.Contains(string(raw), k) {
			t.Errorf("schema generator is missing %s", k)
		}
	}
}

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
