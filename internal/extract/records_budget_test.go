package extract

import (
	"encoding/json"
	"strings"
	"testing"
)

func rawRecords(t *testing.T, recs ...string) []json.RawMessage {
	t.Helper()
	out := make([]json.RawMessage, len(recs))
	for i, r := range recs {
		if !json.Valid([]byte(r)) {
			t.Fatalf("invalid JSON record %d: %s", i, r)
		}
		out[i] = json.RawMessage(r)
	}
	return out
}

// A single DataCite-like record larger than the records budget must be kept (trimmed), never dropped to [].
func TestBudgetRecordsKeepsSingleLargeRecordAtMaxChars2000(t *testing.T) {
	abstract := strings.Repeat("Synthetic abstract sentence about an example dataset. ", 120) // ~6.5K chars
	rec := `{"doi":"10.0000/example.1","title":"Example Dataset","url":"https://example.org/datasets/1","abstract":"` + abstract + `","year":2024,"score":1.50}`
	recs := rawRecords(t, rec)

	const maxChars, markdownLen = 2000, 1000
	res := BudgetRecordsForMaxChars(recs, maxChars, markdownLen)
	if len(res.Records) != 1 {
		t.Fatalf("records = %d, want the first record kept", len(res.Records))
	}
	if !res.Truncated || !res.FirstRecordTrimmed {
		t.Fatalf("truncated=%v firstRecordTrimmed=%v, want both true", res.Truncated, res.FirstRecordTrimmed)
	}
	got := string(res.Records[0])
	if n := jsonUTF16Len(res.Records[0]) + 2; n > maxChars-markdownLen {
		t.Fatalf("trimmed records JSON is %d chars, budget %d", n, maxChars-markdownLen)
	}
	var m map[string]any
	if err := json.Unmarshal(res.Records[0], &m); err != nil {
		t.Fatalf("trimmed record is not valid JSON: %v\n%s", err, got)
	}
	if m["doi"] != "10.0000/example.1" || m["title"] != "Example Dataset" || m["url"] != "https://example.org/datasets/1" {
		t.Fatalf("short fields must be untouched: %s", got)
	}
	if a, _ := m["abstract"].(string); !strings.HasSuffix(a, recordsBudgetEllipsis) || len([]rune(a)) < recordsBudgetMinStringRunes {
		t.Fatalf("abstract should be cut with an ellipsis: %q", a)
	}
	// Key order and number text are preserved for a byte-faithful splice back into the hub response.
	if !strings.HasPrefix(got, `{"doi":`) || !strings.HasSuffix(got, `"year":2024,"score":1.50}`) {
		t.Fatalf("key order / number text changed: %s", got)
	}
}

func TestBudgetRecordsUnchangedWhenAllFit(t *testing.T) {
	recs := rawRecords(t, `{"b":1,"a":"<x>&y"}`, `{"c":[1,2,{"d":null}]}`)
	res := BudgetRecordsForMaxChars(recs, 2000, 100)
	if res.Truncated || len(res.Records) != 2 || string(res.Records[0]) != `{"b":1,"a":"<x>&y"}` {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestBudgetRecordsDropsWholeTrailingRecords(t *testing.T) {
	big := `{"text":"` + strings.Repeat("z", 400) + `"}`
	recs := rawRecords(t, `{"id":1}`, `{"id":2}`, big)
	res := BudgetRecordsForMaxChars(recs, 300, 0)
	if !res.Truncated || res.FirstRecordTrimmed || len(res.Records) != 2 {
		t.Fatalf("want first two records whole, got %+v", res)
	}
}

// maxChars stays a hard cap: a budget too small for the record's structure returns no record (never an overshoot).
func TestBudgetRecordsHardCapWhenBudgetIsTiny(t *testing.T) {
	rec := `{"a":"` + strings.Repeat("x", 500) + `","nested":{"list":["` + strings.Repeat("y", 500) + `"]}}`
	res := BudgetRecordsForMaxChars(rawRecords(t, rec), 50, 14)
	if len(res.Records) != 0 || !res.Truncated || res.Records == nil {
		t.Fatalf("want an empty, truncated records array, got %+v", res)
	}
	// When markdown used the whole budget, not even "[]" fits: records are reported absent (null).
	if res := BudgetRecordsForMaxChars(rawRecords(t, rec), 50, 50); res.Records != nil || !res.Truncated {
		t.Fatalf("want null records when the budget cannot hold [], got %+v", res)
	}
}

// Nested strings are cut too, and the trimmed record lands within the budget.
func TestBudgetRecordsTrimsNestedStrings(t *testing.T) {
	rec := `{"a":"` + strings.Repeat("x", 500) + `","nested":{"list":["` + strings.Repeat("y", 500) + `"]}}`
	const budget = 120
	res := BudgetRecordsForMaxChars(rawRecords(t, rec), budget, 0)
	if len(res.Records) != 1 || !res.FirstRecordTrimmed {
		t.Fatalf("want the first record trimmed, got %+v", res)
	}
	if n := jsonUTF16Len(res.Records[0]) + 2; n > budget {
		t.Fatalf("trimmed records JSON is %d chars, budget %d", n, budget)
	}
	var m map[string]any
	if err := json.Unmarshal(res.Records[0], &m); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	a := m["a"].(string)
	list := m["nested"].(map[string]any)["list"].([]any)
	s := list[0].(string)
	if !strings.HasSuffix(a, recordsBudgetEllipsis) || !strings.HasSuffix(s, recordsBudgetEllipsis) {
		t.Fatalf("both long values must be cut: a=%q list[0]=%q", a, s)
	}
	if len([]rune(a)) < recordsBudgetMinStringRunes {
		t.Fatalf("value cut below the %d-rune floor: %d", recordsBudgetMinStringRunes, len([]rune(a)))
	}
}

func TestJSONUTF16LenMatchesJavaScript(t *testing.T) {
	// JSON.stringify("é😀").length === 5 ('"' + 1 + 2 + '"').
	if n := jsonUTF16Len([]byte(`"é😀"`)); n != 5 {
		t.Fatalf("jsonUTF16Len = %d, want 5", n)
	}
}

func TestBudgetRecordsPreservesURLFields(t *testing.T) {
	longURL := "https://www.active.com/running/races/annual-spring-half-marathon-and-10k-championship-2026"
	prose := strings.Repeat("Long event description text with lots of details. ", 40)
	rec := `{"title":"Spring Half Marathon","url":"` + longURL + `","canonicalUrl":"` + longURL + `/register","description":"` + prose + `"}`
	const budget = 320
	res := BudgetRecordsForMaxChars(rawRecords(t, rec), budget, 0)
	if len(res.Records) != 1 || !res.FirstRecordTrimmed {
		t.Fatalf("want trimmed first record, got %+v", res)
	}
	var m map[string]any
	if err := json.Unmarshal(res.Records[0], &m); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if m["url"] != longURL {
		t.Fatalf("url was truncated or modified: got %q, want %q", m["url"], longURL)
	}
	if m["canonicalUrl"] != longURL+"/register" {
		t.Fatalf("canonicalUrl was truncated or modified: got %q", m["canonicalUrl"])
	}
	if d, _ := m["description"].(string); !strings.HasSuffix(d, recordsBudgetEllipsis) {
		t.Fatalf("expected prose description to be trimmed, got %q", d)
	}
}
