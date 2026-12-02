package dsl

import (
	"reflect"
	"testing"
)

func TestApplyDedupeByIdempotentWithMergedFields(t *testing.T) {
	input := []map[string]any{
		{"id": "req-1", "city": "Austin", "remote": false},
		{"id": "req-1", "city": "Dallas", "remote": true},
		{"id": "req-2", "city": "Seattle", "remote": false},
	}
	dd := &DedupeSpec{
		KeyPaths:          []string{"id"},
		MergeTextPaths:    []string{"city"},
		MergeTargetField:  "cities",
		OrBoolPaths:       []string{"remote"},
		OrBoolTargetField: "isRemote",
	}

	once := ApplyDedupeBy(input, dd)
	twice := ApplyDedupeBy(once, dd)
	if !reflect.DeepEqual(once, twice) {
		t.Fatalf("ApplyDedupeBy is not idempotent:\nonce:  %#v\ntwice: %#v", once, twice)
	}
}

func TestApplySortNumericStrictWeakOrderingWithNaNAndInvalidValues(t *testing.T) {
	input := []map[string]any{
		{"id": "a", "score": 30.0},
		{"id": "b", "score": "NaN"},
		{"id": "c", "score": 10.0},
		{"id": "d", "score": "+Inf"},
		{"id": "e", "score": 20.0},
	}

	sorted := ApplySort(input, []SortKeySpec{{Field: "score", Type: "num", Dir: "asc"}})
	// Valid numbers 10, 20, 30 must sort monotonically ahead of non-finite/invalid values ("NaN", "+Inf"),
	// and sorting again must be strictly idempotent.
	wantOrder := []string{"c", "e", "a", "b", "d"}
	for i, wantID := range wantOrder {
		if gotID, _ := sorted[i]["id"].(string); gotID != wantID {
			t.Fatalf("ApplySort(num asc) broken by NaN/Inf at index %d: got %v, want %v", i, extractIDsForTest(sorted), wantOrder)
		}
	}
	resorted := ApplySort(sorted, []SortKeySpec{{Field: "score", Type: "num", Dir: "asc"}})
	if !reflect.DeepEqual(sorted, resorted) {
		t.Fatalf("ApplySort is not idempotent: %v vs %v", extractIDsForTest(sorted), extractIDsForTest(resorted))
	}
}

func extractIDsForTest(items []map[string]any) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i], _ = it["id"].(string)
	}
	return out
}
