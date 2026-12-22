package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2PrimitiveValidationCases runs the DSL v2 validation case tables.
func TestDSLV2PrimitiveValidationCases(t *testing.T) {
	for _, table := range []struct {
		file     string
		minCases int
	}{
		{"tuple_and_json_fields_validation_cases.json", 20},
		{"unnest_tree_and_xml_validation_cases.json", 24},
		{"record_origin_and_pagination_validation_cases.json", 26},
		{"url_query_refs_and_tree_walk_validation_cases.json", 26},
		{"page_probes_and_title_guards_validation_cases.json", 10},
		{"html_table_options_validation_cases.json", 10},
		{"record_object_and_scalar_rows_validation_cases.json", 12},
	} {
		t.Run(table.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("dsl", "testdata", table.file))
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
			if len(cases) < table.minCases {
				t.Fatalf("expected >= %d cases, got %d", table.minCases, len(cases))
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
		})
	}
}
