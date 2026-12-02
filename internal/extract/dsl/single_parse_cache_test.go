package dsl

import (
	"fmt"
	"strings"
	"testing"
)

func TestDSLV2MultiVariantSingleDecodeAllocationCeiling(t *testing.T) {
	var items []string
	for i := 0; i < 40; i++ {
		items = append(items, fmt.Sprintf(`{"id":"item-%d","title":"Scholarly Record %d","year":2025,"venue":"NeurIPS","authors":[{"name":"Author %d"}]}`, i, i, i))
	}
	payload := `{"total":40,"results":[` + strings.Join(items, ",") + `]}`

	singleSpec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Emit: EmitSpec{
			TitleTemplate: "Search Results",
			Sections: []SectionSpec{
				{
					ArrayPath: "results",
					Limit:     25,
					Columns: []TableColumnSpec{
						{Header: "ID", Template: "{id}"},
						{Header: "Title", Template: "{title}"},
					},
				},
			},
		},
	}

	multiVariantSpec := Spec{
		DSL: Version2,
		Variants: []VariantSpec{
			{
				When: ShapePredicate{HasPath: "paperId"},
				Spec: Spec{
					Source: SourceSpec{Kind: "json"},
					Emit:   EmitSpec{TitleTemplate: "{title}"},
				},
			},
			{
				When: ShapePredicate{HasPath: "results"},
				Spec: singleSpec,
			},
		},
	}

	in := Input{Body: payload, URL: "https://example.org/api/search"}

	allocsSingle := testing.AllocsPerRun(50, func() {
		doc, ok := Execute(singleSpec, in, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatal("singleSpec failed")
		}
	})
	allocsMulti := testing.AllocsPerRun(50, func() {
		doc, ok := Execute(multiVariantSpec, in, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatal("multiVariantSpec failed")
		}
	})

	// Before sharing variantEvalCache into readJSONSource, multiVariantSpec decoded the entire 40-item JSON
	// twice (> 1.45x the allocations of singleSpec). With single-parse cache reuse, overhead is tiny (< 1.10x + 6).
	if allocsMulti > allocsSingle*1.10+6 {
		t.Fatalf("multiVariantSpec double-decoded JSON: single=%.1f allocs/op, multi=%.1f allocs/op (ratio=%.2fx)",
			allocsSingle, allocsMulti, allocsMulti/allocsSingle)
	}
}
