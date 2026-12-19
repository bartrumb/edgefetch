package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2VersionOrderValidation runs the case table (`sort` keys incl.
// `type: version`, collection `scalarRows`, the `prerelease` condition op and `pagination.totalOnly`) through
// the Go spec validator.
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

func TestDSLV2SortTypeNames(t *testing.T) {
	for _, ty := range []string{"str", "num", "date", "bool", "version", "semverCore"} {
		if !dsl.ValidSortType(ty) {
			t.Errorf("Go rejects sort type %q", ty)
		}
	}
	if dsl.ValidSortType("semver") {
		t.Error("Go accepts an unknown sort type")
	}
}
