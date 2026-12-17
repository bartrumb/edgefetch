package jobs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// JSONRecordsRawResult is the JSON text served for scrape format "json".
type JSONRecordsRawResult struct {
	// JSON is the original body byte-for-byte when no filter applied, or a JSON array of the matching records (each
	// record's original bytes, unchanged) when a jsonFilter applied.
	JSON           string `json:"json"`
	FilterApplied  bool   `json:"filterApplied"`
	TotalRecords   int    `json:"totalRecords"`
	MatchedRecords int    `json:"matchedRecords"`
}

// recordArrayContainerKeys mirrors the container keys ChunkJSONRecords looks under for a top-level object.
var recordArrayContainerKeys = []string{"jobs", "postings", "jobPostings", "results", "data", "items"}

// FilterJSONRecordsRaw keeps JSON as JSON. It returns nil when rawBody is not valid JSON. Without a jsonFilter (or
// when the body has no record array to filter) JSON is rawBody unchanged; with one, JSON is an array of the matching
// records selected by the same matcher ChunkJSONRecords uses, so Markdown and JSON output agree.
func FilterJSONRecordsRaw(rawBody, jsonFilter string) *JSONRecordsRawResult {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\ufeff"))
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return nil
	}
	out := &JSONRecordsRawResult{JSON: rawBody}
	rawRecords := rawJSONRecordArray(trimmed)
	out.TotalRecords = len(rawRecords)
	out.MatchedRecords = len(rawRecords)
	clauses := parseJSONFilterClauses(strings.TrimSpace(jsonFilter))
	if len(clauses) == 0 || len(rawRecords) == 0 {
		return out
	}
	var buf bytes.Buffer
	buf.WriteByte('[')
	matched := 0
	for _, raw := range rawRecords {
		rec, ok := SafeJSONParse(string(raw)).(map[string]any)
		if !ok || !recordMatchesJSONFilter(rec, clauses) {
			continue
		}
		if matched > 0 {
			buf.WriteByte(',')
		}
		buf.Write(raw)
		matched++
	}
	buf.WriteByte(']')
	out.JSON = buf.String()
	out.FilterApplied = true
	out.MatchedRecords = matched
	return out
}

// rawJSONRecordArray returns the raw bytes of each record in a top-level array of objects, or in the first
// recordArrayContainerKeys array of objects under a top-level object. It returns nil when there is no record array.
func rawJSONRecordArray(trimmed string) []json.RawMessage {
	allObjects := func(items []json.RawMessage) bool {
		if len(items) == 0 {
			return false
		}
		for _, it := range items {
			t := bytes.TrimSpace(it)
			if len(t) == 0 || t[0] != '{' {
				return false
			}
		}
		return true
	}
	switch trimmed[0] {
	case '[':
		var items []json.RawMessage
		if json.Unmarshal([]byte(trimmed), &items) != nil || !allObjects(items) {
			return nil
		}
		return items
	case '{':
		var root map[string]json.RawMessage
		if json.Unmarshal([]byte(trimmed), &root) != nil {
			return nil
		}
		for _, key := range recordArrayContainerKeys {
			cand, ok := root[key]
			if !ok {
				continue
			}
			var items []json.RawMessage
			if json.Unmarshal(cand, &items) == nil && allObjects(items) {
				return items
			}
		}
	}
	return nil
}

// RecordFilter is a parsed jsonFilter for callers that stream records one at a time (search_artifact).
type RecordFilter struct{ clauses []jsonFilterClause }

// ParseRecordFilter parses a jsonFilter. Unlike the scrape path, which ignores a clause it cannot read, it reports
// the clause, because dropping one would return records the caller asked to exclude.
func ParseRecordFilter(filter string) (*RecordFilter, error) {
	f := &RecordFilter{}
	for _, part := range reJSONFilterSplit.Split(strings.TrimSpace(filter), -1) {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		parsed := parseJSONFilterClauses(part)
		if len(parsed) != 1 {
			return nil, fmt.Errorf("filter clause %q is not field=value, field!=value or field~regex", part)
		}
		c := parsed[0]
		if c.op == "~" && c.re == nil && (len(c.value) > 256 || reRegexMetachar.MatchString(c.value)) {
			return nil, fmt.Errorf("filter clause %q has an invalid or unsupported regular expression", part)
		}
		f.clauses = append(f.clauses, c)
	}
	if len(f.clauses) == 0 {
		return nil, errors.New("filter needs at least one clause such as field=value")
	}
	return f, nil
}

// MatchesJSON reports whether one record's JSON text satisfies every clause. Text that is not a JSON object never does.
func (f *RecordFilter) MatchesJSON(raw string) bool {
	rec, ok := SafeJSONParse(raw).(map[string]any)
	return ok && rec != nil && recordMatchesJSONFilter(rec, f.clauses)
}

// RecordContainerKeys lists the keys ChunkJSONRecords looks under for a record array, in priority order.
func RecordContainerKeys() []string { return slices.Clone(recordArrayContainerKeys) }

// RecordContainerKey returns the key of the array rawJSONRecordArray would use under a top-level object, or "".
func RecordContainerKey(object string) string {
	var root map[string]json.RawMessage
	if json.Unmarshal([]byte(object), &root) != nil {
		return ""
	}
	for _, key := range recordArrayContainerKeys {
		if v := bytes.TrimSpace(root[key]); len(v) > 0 && v[0] == '[' && len(rawJSONRecordArray(string(v))) > 0 {
			return key
		}
	}
	return ""
}
