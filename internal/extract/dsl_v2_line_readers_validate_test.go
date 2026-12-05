package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2LineReadersValidation runs the shared PRIMITIVES-RFC P11 line-reader case table (`delimited`,
// `text.mode: lines | keyValue`, section `recordLimit`) through the Go spec validator.
// hub/test/adapter-dsl-line-readers.test.ts runs the same table through the manifest compiler, so the two
// validators must agree case by case, down to the rejection message (`error`).
func TestDSLV2LineReadersValidation(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("dsl", "testdata", "line_readers_validation_cases.json"))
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
	if len(cases) < 40 {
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
			if tc.Error == "" || !strings.HasSuffix(verr.Error(), "."+tc.Error) {
				t.Fatalf("error %q, want suffix %q", verr, tc.Error)
			}
		})
	}
}
