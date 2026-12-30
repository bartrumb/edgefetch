package extract

import (
	"strings"
	"testing"
)

func TestHydrationRecordsNeverTruncateIDWithEllipsisAndDropLinklessFieldSchemas(t *testing.T) {
	// 1. Long exact IDs (up to 160 chars) must stay verbatim without an ellipsis; overlong IDs are omitted, never mangled.
	longID := "ari:cloud:jira:9f86d081-884c-7d65-9a2f-eaa0c55ad015:issue/10042-exact-identifier-over-80-chars-0123456789"
	overlongID := strings.Repeat("x", 200)
	root := map[string]any{
		"items": []any{
			map[string]any{"id": longID, "title": "First Issue", "url": "https://example.com/i/1", "date": "2026-12-29"},
			map[string]any{"id": overlongID, "title": "Second Issue", "url": "https://example.com/i/2", "date": "2026-12-28"},
			map[string]any{"id": "SHORT-3", "title": "Third Issue", "url": "https://example.com/i/3", "date": "2026-12-27"},
		},
	}
	res := distillRecords(root, "https://example.com/", 20)
	if res == nil || len(res.records) != 3 {
		t.Fatalf("expected 3 records, got %+v", res)
	}
	if got, _ := res.records[0]["id"].(string); got != longID || strings.Contains(got, "…") {
		t.Fatalf("long ID should stay exact without ellipsis, got %q", got)
	}
	if got, ok := res.records[1]["id"]; ok {
		t.Fatalf("overlong ID should be omitted rather than truncated with ellipsis, got %q", got)
	}
	if got, _ := res.records[2]["id"].(string); got != "SHORT-3" {
		t.Fatalf("short ID = %q, want SHORT-3", got)
	}

	// 2. Jira field-definition / Confluence macro arrays ({id, name, type}, no links or substantive content) must be dropped.
	noiseRoot := map[string]any{
		"catalog": []any{
			map[string]any{"id": "customfield_10001", "name": "Story Points", "type": "number"},
			map[string]any{"id": "customfield_10002", "name": "Sprint", "type": "array"},
			map[string]any{"id": "customfield_10003", "name": "Epic Link", "type": "string"},
			map[string]any{"id": "customfield_10004", "name": "Fix Versions", "type": "array"},
		},
		"macros": []any{
			map[string]any{"id": "toc", "title": "Table of Contents", "description": "Inserts a table of contents for headings on the page."},
			map[string]any{"id": "code", "title": "Code Block", "description": "Displays syntax highlighted code blocks inside the page."},
			map[string]any{"id": "panel", "title": "Info Panel", "description": "Highlights important callout text inside a shaded box."},
		},
	}
	if got := distillRecords(noiseRoot, "https://jira.example.com/browse/X-1", 20); got != nil {
		t.Fatalf("expected Jira field schemas and editor macros to be ignored, got %+v", got.records)
	}
}
