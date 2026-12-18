package dsl

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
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
// (validateEachSpecV2) in lockstep with ValidateEachSpec.
func TestDSLV2EachSchemaAndCompilerAgree(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	for _, c := range []struct {
		name    string
		pattern string
		goList  []string
	}{
		{"value formats", `(?s)DSL_V2_EACH_VALUE_FORMATS = new Set\(\[(.*?)\]\)`, eachValueFormats},
		{"raw step ops", `(?s)DSL_V2_EACH_RAW_STEP_OPS = new Set\(\[(.*?)\]\)`, eachRawStepOps},
		{"page-scoped keys", `(?s)DSL_V2_EACH_PAGE_SCOPED_KEYS = \[(.*?)\];`, eachPageScopedKeyNames},
		{"conflict keys", `(?s)DSL_V2_EACH_CONFLICT_KEYS = \[(.*?)\];`, eachConflictKeyNames},
	} {
		js := jsQuotedList(t, raw, c.pattern)
		goL := sortedCopy(c.goList)
		if strings.Join(js, ",") != strings.Join(goL, ",") {
			t.Errorf("%s differ:\n  JS: %v\n  Go: %v", c.name, js, goL)
		}
	}
	mm := regexp.MustCompile(`DSL_V2_EACH_MAX_DEPTH = (\d+);`).FindSubmatch(raw)
	if mm == nil || string(mm[1]) != strconv.Itoa(MaxEachDepth) {
		t.Errorf("DSL_V2_EACH_MAX_DEPTH in JS = %q, Go = %d", mm, MaxEachDepth)
	}
	for _, k := range []string{"'each'", "'dedupe'", "eachDedupe: new Set(['ignoreCase'])"} {
		if !strings.Contains(string(raw), k) {
			t.Errorf("schema generator is missing %s", k)
		}
	}
}

// TestDSLV2AggregateSchemaAndCompilerAgree pins the JS `max` / `min` types and messages to the Go ones.
func TestDSLV2AggregateSchemaAndCompilerAgree(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	types := jsQuotedList(t, src, `export const DSL_V2_AGGREGATE_TYPES = new Set\(\[([^\]]*)\]\)`)
	goTypes := sortedCopy(aggregateTypes)
	if got, want := strings.Join(types, ","), strings.Join(goTypes, ","); got != want {
		t.Errorf("DSL_V2_AGGREGATE_TYPES = %s, Go = %s", got, want)
	}
	for name, msg := range map[string]string{
		"type":     AggregateErrType,
		"typeOnly": AggregateErrTypeOnly,
		"join":     AggregateErrJoin,
	} {
		if !strings.Contains(string(src), name+": '"+msg+"',") {
			t.Errorf("DSL_V2_AGGREGATE_ERRORS.%s does not match Go %q", name, msg)
		}
	}
}
