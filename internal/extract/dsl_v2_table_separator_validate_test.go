package extract

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func tableSeparatorValidateSpec(sep string) dsl.Spec {
	return dsl.Spec{
		DSL:    dsl.Version2,
		Source: dsl.SourceSpec{Kind: "json"},
		Emit: dsl.EmitSpec{
			TitleTemplate: "T",
			Sections: []dsl.SectionSpec{{
				ArrayPath:      "items",
				TableSeparator: sep,
				Columns:        []dsl.TableColumnSpec{{Header: "A", Paths: []string{"a"}}},
			}},
		},
	}
}

func TestValidateDSLV2TableSeparator(t *testing.T) {
	for _, ok := range []string{"", dsl.TableSeparatorCompact} {
		if err := validateDSLV2SpecGo("t", tableSeparatorValidateSpec(ok), 0); err != nil {
			t.Fatalf("tableSeparator %q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"spaced", "COMPACT", "|---|"} {
		err := validateDSLV2SpecGo("t", tableSeparatorValidateSpec(bad), 0)
		if err == nil || !strings.Contains(err.Error(), "tableSeparator") {
			t.Fatalf("tableSeparator %q: want tableSeparator error, got %v", bad, err)
		}
	}
}
