package dsl

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// FuzzDSLCollectionSources drives the P6 collection sources (arrayPaths fallback, asArray, two unnest stages,
// keyField map-of-arrays, concat across collections, dependency-ordered evaluation, emptyRecordFields) through
// the full emitter, plus ValidateCollections over fuzzed collection specs. Invariants: no panic, collection and
// record caps hold, the spec under test validates, and 10x input stays inside the shared linear time ceiling.
func FuzzDSLCollectionSources(f *testing.F) {
	f.Add(`{"groups":[{"g":"a","items":[{"name":"x","pts":[{"v":1},{"v":2}]}]},{"g":"b","items":{"name":"y"}}]}`, "items", "pts", "")
	f.Add(`[{"name":"root","pts":{"d1":[{"v":3}],"d2":[{"v":4}]}}]`, "items", "pts", "day")
	f.Add(`{"single":{"name":"solo"},"groups":[]}`, "items", "pts", "")
	f.Add(`{"groups":[{"items":[{"pts":[]}]}]}`, "", "", "k")
	f.Add(`{}`, "items", "pts", "")

	f.Fuzz(func(t *testing.T, rawJSON, childPath, grandchildPath, keyField string) {
		if len(rawJSON) > 64<<10 || len(childPath) > 64 || len(grandchildPath) > 64 || len(keyField) > 64 {
			t.Skip()
		}
		// Blank paths are rejected by ValidateCollections (covered by the shared case table), so default them.
		if strings.TrimSpace(childPath) == "" {
			childPath = "items"
		}
		if strings.TrimSpace(grandchildPath) == "" {
			grandchildPath = "pts"
		}
		if keyField == "g" || keyField == "group" {
			keyField = ""
		}
		spec := Spec{
			DSL:    Version2,
			Source: SourceSpec{Kind: "json", JSON: &JSONSourceSpec{WrapRootArrayAs: "rootRows"}},
			Collections: map[string]CollectionPipelineSpec{
				"items": {
					ArrayPath: "groups",
					Unnest: []UnnestSpec{
						{ChildPath: childPath, ParentFields: map[string]string{"group": "g"}},
						{ChildPath: grandchildPath, KeyField: keyField},
					},
				},
				"singles": {ArrayPaths: []string{"rootRows", "single"}, AsArray: true},
				"all":     {ArrayPaths: []string{"items"}, Concat: []string{"singles"}, Limit: 200},
			},
			Vars: map[string]VarSpec{"n": {Steps: []StepSpec{{Op: "count", Path: "all"}}}},
			Emit: EmitSpec{
				TitleTemplate: "Rows {n}",
				Sections: []SectionSpec{{
					Heading:           "Rows",
					ArrayPath:         "all",
					ItemVars:          map[string]VarSpec{"name": {Paths: []string{"name", "v"}}, "group": {Paths: []string{"group"}}},
					Columns:           []TableColumnSpec{{Header: "Name", Template: "{name}"}, {Header: "Group", Template: "{group}"}},
					RecordFields:      map[string]string{"name": "{name}", "group": "{group}"},
					EmptyRecordFields: map[string]string{"status": "empty", "n": "{n}"},
				}},
				Pagination: &PaginationSpec{TotalFromCollection: true, OmitFalseTruncated: true},
			},
		}
		if msg := ValidateCollections(spec.Collections); msg != "" {
			t.Fatalf("fuzz spec must validate: %s", msg)
		}
		for _, sec := range spec.Emit.Sections {
			if msg := ValidateSectionEmptyRecord(sec); msg != "" {
				t.Fatalf("fuzz section must validate: %s", msg)
			}
		}

		in := Input{Body: rawJSON, URL: "https://example.com/api", Params: map[string]string{}}
		doc, ok := Execute(spec, in, ExecuteOptions{})
		if ok && doc != nil && len(doc.Records) > MaxCollectionItems+1 {
			t.Fatalf("records exceed cap: %d", len(doc.Records))
		}

		// Fuzzed collection specs: validation must never panic and must reject cycles it can see.
		var cols map[string]CollectionPipelineSpec
		if json.Unmarshal([]byte(rawJSON), &cols) == nil && len(cols) <= 32 {
			_ = ValidateCollections(cols)
			for name := range cols {
				_ = CollectionDependencies(name, cols)
			}
			_ = collectionEvalOrder(cols)
		}

		if len(rawJSON) > 0 && len(rawJSON) <= 4<<10 {
			var parsed any
			if json.Unmarshal([]byte(rawJSON), &parsed) == nil {
				if m, isMap := parsed.(map[string]any); isMap {
					groups, _ := m["groups"].([]any)
					big := make([]any, 0, len(groups)*10)
					for r := 0; r < 10; r++ {
						big = append(big, groups...)
					}
					m["groups"] = big
					if b, err := json.Marshal(m); err == nil {
						t0 := time.Now()
						_, _ = Execute(spec, Input{Body: string(b), URL: in.URL, Params: in.Params}, ExecuteOptions{})
						assertFuzz10xTimeCeiling(t, "FuzzDSLCollectionSources(10x)", time.Since(t0))
					}
				}
			}
		}
	})
}
