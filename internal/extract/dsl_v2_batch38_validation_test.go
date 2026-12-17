package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func TestDSLV2Batch38ValidationCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("dsl", "testdata", "batch38_validation_cases.json"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var cases []struct {
		Name  string          `json:"name"`
		Valid bool            `json:"valid"`
		Error string          `json:"error"`
		Spec  json.RawMessage `json:"spec"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("Unmarshal cases: %v", err)
	}
	if len(cases) < 26 {
		t.Fatalf("expected >= 26 cases, got %d", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var spec dsl.Spec
			err := json.Unmarshal(tc.Spec, &spec)
			if err == nil {
				err = validateDSLV2SpecGo("t", spec, 0)
			}
			if err == nil {
				err = validateDSLV2SpecTemplateLiteralsGo("test-manifest", "t", spec, 0)
			}
			if tc.Valid {
				if err != nil {
					t.Fatalf("expected valid spec, got error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.Error)
			}
			if !strings.Contains(err.Error(), tc.Error) {
				t.Fatalf("expected error containing %q, got %q", tc.Error, err.Error())
			}
		})
	}
}
