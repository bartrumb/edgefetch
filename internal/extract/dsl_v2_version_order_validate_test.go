package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2VersionOrderValidation runs the shared PRIMITIVES-RFC P9 case table (`sort` keys incl.
// `type: version`, collection `scalarRows`, the `prerelease` condition op and `pagination.totalOnly`) through
// the Go spec validator. hub/test/adapter-dsl-version-order.test.ts runs the same table through the manifest
// compiler, so the two validators must agree case by case, down to the rejection message (`error`).
func TestDSLV2VersionOrderValidation(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("dsl", "testdata", "version_validation_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string          `json:"name"`
		Valid bool            `json:"valid"`
		Error string          `json:"error"`
		Spec  json.RawMessage `json:"spec"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 25 {
		t.Fatalf("expected the shared case table, got %d cases", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var spec dsl.Spec
			verr := json.Unmarshal(tc.Spec, &spec)
			if verr == nil {
				verr = validateDSLV2SpecGo("t", spec, 0)
			}
			if tc.Valid {
				if verr != nil {
					t.Fatalf("want valid, got %v", verr)
				}
				return
			}
			if verr == nil {
				t.Fatal("want invalid, got nil error")
			}
			if tc.Error == "" || !strings.HasSuffix(verr.Error(), tc.Error) {
				t.Fatalf("error %q, want suffix %q", verr, tc.Error)
			}
		})
	}
}

// TestDSLV2VersionOrderSchemaAndCompilerAgree pins the JS sort types and P9 bounds to the Go ones.
func TestDSLV2VersionOrderSchemaAndCompilerAgree(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	types := scalarJSSetEntries(t, src, `export const DSL_V2_SORT_TYPES = new Set\(\[([^\]]*)\]\)`)
	for _, ty := range types {
		if ty == "" || !dsl.ValidSortType(ty) {
			t.Errorf("JS sort type %q rejected by Go", ty)
		}
	}
	for _, ty := range []string{"str", "num", "date", "bool", "version", "semverCore"} {
		if !containsStr(types, ty) {
			t.Errorf("Go sort type %q missing from JS", ty)
		}
	}
	if dsl.ValidSortType("semver") {
		t.Error("Go accepts a sort type outside the JS enum")
	}
	for name, want := range map[string]int{
		"maxVersionBytes":        dsl.MaxVersionBytes,
		"maxVersionSegments":     dsl.MaxVersionSegments,
		"maxVersionSegmentBytes": dsl.MaxVersionSegmentBytes,
		"maxVersionTagParts":     dsl.MaxVersionTagParts,
		"maxSortKeys":            dsl.MaxSortKeys,
	} {
		m := regexp.MustCompile(`\b` + name + `: (\d+),`).FindSubmatch(src)
		if m == nil || string(m[1]) != strconv.Itoa(want) {
			t.Errorf("DSL_V2_VERSION_LIMITS.%s in JS = %q, Go = %d", name, m, want)
		}
	}
}

// TestDSLV2AggregateSchemaAndCompilerAgree pins the JS `max` / `min` types and messages to the Go ones.
func TestDSLV2AggregateSchemaAndCompilerAgree(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatalf("read schema generator: %v", err)
	}
	types := scalarJSSetEntries(t, src, `export const DSL_V2_AGGREGATE_TYPES = new Set\(\[([^\]]*)\]\)`)
	goTypes := dsl.AggregateTypes()
	sort.Strings(goTypes)
	if got, want := strings.Join(types, ","), strings.Join(goTypes, ","); got != want {
		t.Errorf("DSL_V2_AGGREGATE_TYPES = %s, Go = %s", got, want)
	}
	for name, msg := range map[string]string{
		"type":     dsl.AggregateErrType,
		"typeOnly": dsl.AggregateErrTypeOnly,
		"join":     dsl.AggregateErrJoin,
	} {
		if !strings.Contains(string(src), name+": '"+msg+"',") {
			t.Errorf("DSL_V2_AGGREGATE_ERRORS.%s does not match Go %q", name, msg)
		}
	}
}
