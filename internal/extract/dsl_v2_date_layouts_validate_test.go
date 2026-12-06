package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2DateLayoutsValidation runs the shared DSL v2 batch 16 `formatDate` case table (`date.layouts`, `date.min`,
// `date.max`) through the Go spec validator. hub/test/adapter-dsl-date-layouts.test.ts runs the same table through
// the manifest compiler, so both validators accept and reject the same specs, and both messages contain `error`.
func TestDSLV2DateLayoutsValidation(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("dsl", "testdata", "date_layouts_validation_cases.json"))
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
	if len(cases) < 20 {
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
			if tc.Error == "" || !strings.Contains(verr.Error(), tc.Error) {
				t.Fatalf("error %q, want it to contain %q", verr, tc.Error)
			}
		})
	}
}
