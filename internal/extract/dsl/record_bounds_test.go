package dsl

import (
	"strings"
	"testing"
)

func TestSanitizeRecordKeyAndEmittedRecordByteCap(t *testing.T) {
	if got := SanitizeRecordKey("__proto__"); got != "" {
		t.Fatalf("expected __proto__ rejected, got %q", got)
	}
	if got := SanitizeRecordKey("constructor"); got != "" {
		t.Fatalf("expected constructor rejected, got %q", got)
	}
	if got := SanitizeRecordKey("a\x00b\U000E0041c"); got != "abc" {
		t.Fatalf("expected control and tag runes stripped, got %q", got)
	}
	if got := SanitizeRecordKey(strings.Repeat("k", 200)); len(got) != MaxRecordKeyBytes {
		t.Fatalf("expected key truncated to %d bytes, got %d", MaxRecordKeyBytes, len(got))
	}
	if got := SanitizeRecordKey(":@x"); got != ":@x" {
		t.Fatalf("expected punctuation key preserved, got %q", got)
	}

	val := strings.Repeat("v", 10_000)
	recs := make([]map[string]any, 0, 260)
	for i := 0; i < 260; i++ {
		recs = append(recs, map[string]any{"field": val})
	}
	doc := &Document{
		Title:    "Test",
		Markdown: "# Test\n\nok",
		Records:  recs,
	}
	out, ok := sanitizeEmittedDocument(doc, nil)
	if !ok || len(out.Records) >= len(recs) {
		t.Fatalf("expected cumulative record byte cap to drop trailing records, got len=%d/%d ok=%v", len(out.Records), len(recs), ok)
	}
}

func TestEmittedRecordByteCapReportsTheCut(t *testing.T) {
	val := strings.Repeat("v", 10_000)
	newDoc := func(returned *int) *Document {
		recs := make([]map[string]any, 0, 260)
		for i := 0; i < 260; i++ {
			recs = append(recs, map[string]any{"field": val, "n": i})
		}
		total := 260
		return &Document{Title: "Test", Markdown: "# Test\n\nok", Records: recs, Total: &total, Returned: returned}
	}
	all := 260
	for name, returned := range map[string]*int{"returned set": &all, "returned unset": nil} {
		out, ok := sanitizeEmittedDocument(newDoc(returned), nil)
		if !ok || len(out.Records) == 0 || len(out.Records) >= 260 {
			t.Fatalf("%s: want some records dropped, got %d ok=%v", name, len(out.Records), ok)
		}
		if out.Truncated == nil || !*out.Truncated {
			t.Fatalf("%s: truncated must be true after records were dropped", name)
		}
		if out.Returned == nil || *out.Returned != len(out.Records) {
			t.Fatalf("%s: returned=%v, want %d", name, out.Returned, len(out.Records))
		}
		if out.Total == nil || *out.Total != 260 {
			t.Fatalf("%s: total must stay 260, got %v", name, out.Total)
		}
	}
	// A route that already reports fewer rows than it emits keeps its own count.
	few := 5
	if out, _ := sanitizeEmittedDocument(newDoc(&few), nil); out.Returned == nil || *out.Returned != 5 {
		t.Fatalf("a smaller returned count must stay, got %v", out.Returned)
	}
	// Nothing dropped: the flags are left as the route set them.
	small := &Document{Title: "T", Markdown: "# T\n\nok", Records: []map[string]any{{"a": "b"}}}
	if out, _ := sanitizeEmittedDocument(small, nil); out.Truncated != nil || out.Returned != nil {
		t.Fatalf("flags set without a cut: truncated=%v returned=%v", out.Truncated, out.Returned)
	}
}

func TestRecordKeysThatCleanToTheSameNameKeepTheSameOneEveryRun(t *testing.T) {
	longA, longB := strings.Repeat("k", MaxRecordKeyBytes)+"_price", strings.Repeat("k", MaxRecordKeyBytes)+"_sku"
	for i := 0; i < 200; i++ {
		doc := &Document{Title: "T", Markdown: "# T\n\nok", Records: []map[string]any{{
			"name\x01": "first", "name\x02": "second", "name\x03": "third",
			longB: "A1", longA: "10",
			"exact\x01": "dirty", "exact": "clean",
			"nested": map[string]any{"id\x02": "two", "id\x01": "one"},
			"list":   []any{map[string]any{"t\x7f": "del", "t\x01": "soh"}},
		}}}
		out, ok := sanitizeEmittedDocument(doc, nil)
		if !ok || len(out.Records) != 1 {
			t.Fatalf("run %d: ok=%v records=%d", i, ok, len(out.Records))
		}
		rec := out.Records[0]
		if rec["name"] != "first" {
			t.Fatalf("run %d: name=%v, want the first key in sorted order", i, rec["name"])
		}
		if got := rec[strings.Repeat("k", MaxRecordKeyBytes)]; got != "10" {
			t.Fatalf("run %d: truncated key holds %v, want the first key in sorted order", i, got)
		}
		if rec["exact"] != "clean" {
			t.Fatalf("run %d: a key that is already clean must win, got %v", i, rec["exact"])
		}
		if nested, _ := rec["nested"].(map[string]any); nested["id"] != "one" {
			t.Fatalf("run %d: nested id=%v", i, nested["id"])
		}
		list, _ := rec["list"].([]any)
		if len(list) != 1 || list[0].(map[string]any)["t"] != "soh" {
			t.Fatalf("run %d: list=%v", i, rec["list"])
		}
	}
}
