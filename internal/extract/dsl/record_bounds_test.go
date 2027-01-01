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
