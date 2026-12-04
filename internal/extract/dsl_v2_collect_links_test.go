package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2CollectLinksValidation runs the shared collectLinks case table through the Go spec validator.
// hub/test/adapter-dsl-collect-links.test.ts runs the same table through the manifest compiler, so the two
// validators must agree case by case.
func TestDSLV2CollectLinksValidation(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("dsl", "testdata", "collect_links_validation_cases.json"))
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
	if len(cases) < 5 {
		t.Fatalf("expected the shared case table, got %d cases", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var spec dsl.Spec
			verr := json.Unmarshal(tc.Spec, &spec)
			if verr == nil {
				verr = validateDSLV2SpecGo("t", spec, 0)
			}
			if tc.Valid && verr != nil {
				t.Fatalf("want valid, got %v", verr)
			}
			if !tc.Valid {
				if verr == nil {
					t.Fatal("want invalid, got nil error")
				}
				t.Logf("rejected: %v", verr)
			}
		})
	}
}
