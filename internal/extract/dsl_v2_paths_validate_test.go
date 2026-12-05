package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2PathValidation checks the PRIMITIVES-RFC P5 path bounds (at most 2 `[*]` fan-outs per path,
// no `[*][*]`) on every path-ish field. hub/test/adapter-dsl-paths.test.ts runs the same table through
// the manifest compiler, so the two validators must agree case by case.
func TestDSLV2PathValidation(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("dsl", "testdata", "path_validation_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string          `json:"name"`
		Valid bool            `json:"valid"`
		Spec  json.RawMessage `json:"spec"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 6 {
		t.Fatalf("expected the shared case table, got %d cases", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var spec dsl.Spec
			if err := json.Unmarshal(tc.Spec, &spec); err != nil {
				t.Fatal(err)
			}
			verr := validateDSLV2SpecGo("t", spec, 0)
			if tc.Valid && verr != nil {
				t.Fatalf("want valid, got %v", verr)
			}
			if !tc.Valid && (verr == nil || !strings.Contains(verr.Error(), "[*]")) {
				t.Fatalf("want a [*] path error, got %v", verr)
			}
		})
	}
}

func TestIsDSLV2PathField(t *testing.T) {
	for _, name := range []string{"path", "paths", "lenOf", "arrayPath", "arrayPaths", "totalPath", "singleObjectPath"} {
		if !isDSLV2PathField(name) {
			t.Errorf("%q should be path-ish", name)
		}
	}
	for _, name := range []string{"pathEquals", "template", "join", "pathParam", "keyVar"} {
		if isDSLV2PathField(name) {
			t.Errorf("%q should not be path-ish", name)
		}
	}
}
