package jobs

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFilterJSONRecordsRawKeepsJSON(t *testing.T) {
	body := "[{\"id\":\"a1\",\"title\":\"Staff Engineer\",\"pay\":1.50,\"note\":\"caf\u00e9 \u2603\"},\n {\"id\":\"b2\",\"title\":\"Designer\"},{\"id\":\"c3\",\"title\":\"Engineer II\"}]"

	// No filter: the body comes back unchanged, byte for byte.
	res := FilterJSONRecordsRaw(body, "")
	if res == nil || res.JSON != body || res.FilterApplied || res.TotalRecords != 3 {
		t.Fatalf("unfiltered: %+v", res)
	}

	// Filter: a JSON array of the matching records with each record's original bytes (1.50 stays 1.50).
	res = FilterJSONRecordsRaw(body, `title~"Engineer"`)
	want := "[{\"id\":\"a1\",\"title\":\"Staff Engineer\",\"pay\":1.50,\"note\":\"caf\u00e9 \u2603\"},{\"id\":\"c3\",\"title\":\"Engineer II\"}]"
	if res == nil || res.JSON != want || !res.FilterApplied || res.TotalRecords != 3 || res.MatchedRecords != 2 {
		t.Fatalf("filtered: got %+v want JSON %s", res, want)
	}
	if !json.Valid([]byte(res.JSON)) {
		t.Fatalf("filtered output is not valid JSON: %s", res.JSON)
	}

	// The JSON and Markdown outputs select the same records.
	md := ChunkJSONRecords(ChunkJSONRecordsParams{RawBody: body, ContentType: "application/json", JSONFilter: `title~"Engineer"`})
	if md == nil || md.MatchedRecords != res.MatchedRecords {
		t.Fatalf("markdown path matched %v, json path matched %d", md, res.MatchedRecords)
	}

	// No matches: an empty array, still JSON.
	if res = FilterJSONRecordsRaw(body, `id=zzz`); res == nil || res.JSON != "[]" || res.MatchedRecords != 0 {
		t.Fatalf("no match: %+v", res)
	}
}

func TestFilterJSONRecordsRawContainerAndNonRecords(t *testing.T) {
	body := `{"meta":{"n":2},"jobs":[{"id":"1","title":"Engineer"},{"id":"2","title":"Analyst"}]}`
	res := FilterJSONRecordsRaw(body, `id=2`)
	if res == nil || res.JSON != `[{"id":"2","title":"Analyst"}]` || res.TotalRecords != 2 {
		t.Fatalf("container: %+v", res)
	}
	// A plain object has no record array: the filter cannot apply and the body is returned unchanged.
	plain := `{"Go": 10, "C": 2}`
	if res = FilterJSONRecordsRaw(plain, `id=2`); res == nil || res.JSON != plain || res.FilterApplied {
		t.Fatalf("plain object: %+v", res)
	}
	if FilterJSONRecordsRaw("<html></html>", "") != nil || FilterJSONRecordsRaw(`{"a":`, "") != nil {
		t.Fatalf("non-JSON must return nil")
	}
}

func TestFilterJSONRecordsRawAndContainerKeyBounded(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"jobs":[`)
	for i := 0; i <= MaxChunkJSONRecords; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(`{"id":"1"}`)
	}
	sb.WriteString(`]}`)
	tooMany := sb.String()
	if got := RecordContainerKey(tooMany); got != "" {
		t.Fatalf("RecordContainerKey(>MaxChunkJSONRecords) = %q, want empty", got)
	}
	if res := FilterJSONRecordsRaw(tooMany, `id=1`); res == nil || res.FilterApplied || res.JSON != tooMany || res.TotalRecords != 0 {
		t.Fatalf("FilterJSONRecordsRaw(>MaxChunkJSONRecords) = %+v, want unfiltered original body", res)
	}

	oversized := `{"jobs":[{"id":"` + strings.Repeat("a", MaxChunkJSONBytes) + `"}]}`
	if got := RecordContainerKey(oversized); got != "" {
		t.Fatalf("RecordContainerKey(>MaxChunkJSONBytes) = %q, want empty", got)
	}
	if res := FilterJSONRecordsRaw(oversized, `id=1`); res != nil {
		t.Fatalf("FilterJSONRecordsRaw(>MaxChunkJSONBytes) = %+v, want nil", res)
	}
}
