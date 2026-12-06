package dsl

import (
	"fmt"
	"strings"
	"testing"
)

// TestAutoColumnsDocumentOrder covers `autoColumns.order: document` (DSL v2 batch 18): firstRowKeys keep the
// first row's source key order, after `exclude`, first occurrence of a duplicate key only; a row that a filter or
// sort moved still traces to its source element; a first row whose keys are all excluded runs the (sorted)
// fallback; singleObjectPath reads the object's own order.
func TestAutoColumnsDocumentOrder(t *testing.T) {
	ex := `"exclude": {"prefixes": ["_", "geo_"], "keys": ["geometry"]}`
	cases := []struct {
		name, ac, extra, body, want string
	}{
		{
			name: "source order after exclude",
			ac:   `{"from": "firstRowKeys", "order": "document", ` + ex + `}`,
			body: `{"rows": [{"c": 3, "_id": "x", "b": "two", "geo_point": {}, "a": "one", "geometry": null}, {"a": "uno", "zz": 1}]}`,
			want: "| c | b | a |\n| --- | --- | --- |\n| 3 | two | one |\n| - | - | uno |",
		},
		{
			name: "duplicate key keeps its first position and the decoded value",
			ac:   `{"from": "firstRowKeys", "order": "document"}`,
			body: `{"rows": [{"b": 1, "a": 2, "b": 3}]}`,
			want: "| b | a |\n| --- | --- |\n| 3 | 2 |",
		},
		{
			name:  "sorted row traces to its source element",
			ac:    `{"from": "firstRowKeys", "order": "document"}`,
			extra: `, "sort": [{"field": "n", "dir": "desc", "type": "number"}]`,
			body:  `{"rows": [{"n": 1, "y": "a"}, {"y": "b", "n": 2, "x": "c"}]}`,
			want:  "| y | n | x |\n| --- | --- | --- |\n| b | 2 | c |\n| a | 1 | - |",
		},
		{
			name: "all keys excluded runs the sorted fallback",
			ac:   `{"from": "firstRowKeys", "order": "document", ` + ex + `, "fallback": {"from": "firstRowKeys"}}`,
			body: `{"rows": [{"geometry": {"t": 1}, "_id": "a1", "geo_shape": null}]}`,
			want: "| _id | geo_shape | geometry |\n| --- | --- | --- |\n| a1 | - | - |",
		},
		{
			name: "maxCols cuts the source order",
			ac:   `{"from": "firstRowKeys", "order": "document", "maxCols": 2}`,
			body: `{"rows": [{"z": 1, "y": 2, "x": 3}]}`,
			want: "| z | y |\n| --- | --- |\n| 1 | 2 |",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := runAutoColumns(t, autoColumnsSpec(t, tc.ac, tc.extra), tc.body)
			if !strings.Contains(doc.Markdown, tc.want) {
				t.Fatalf("markdown:\n%s\nwant:\n%s", doc.Markdown, tc.want)
			}
		})
	}

	// Without `order`, the same first row stays sorted.
	doc := runAutoColumns(t, autoColumnsSpec(t, `{"from": "firstRowKeys"}`, ""), `{"rows": [{"c": 3, "b": 2, "a": 1}]}`)
	if !strings.Contains(doc.Markdown, "| a | b | c |") {
		t.Fatalf("default order changed:\n%s", doc.Markdown)
	}
}

func TestAutoColumnsDocumentOrderSingleObject(t *testing.T) {
	spec := autoColumnsSpec(t, `{"from": "firstRowKeys", "order": "document"}`, "")
	spec.Emit.Sections[0].ArrayPath = ""
	spec.Emit.Sections[0].SingleObjectPath = "row"
	if msg := ValidateSectionAutoColumns(spec.Emit.Sections[0]); msg != "" {
		t.Fatal(msg)
	}
	doc := runAutoColumns(t, spec, `{"row": {"zeta": "z", "alpha": "a"}}`)
	if !strings.Contains(doc.Markdown, "| zeta | alpha |\n| --- | --- |\n| z | a |") {
		t.Fatalf("markdown:\n%s", doc.Markdown)
	}
}

// TestAutoColumnsRecordLimit covers P11 `recordLimit` on an autoColumns table with `records` (DSL v2 batch 18):
// every row up to `limit` renders and only the first recordLimit rows emit records.
func TestAutoColumnsRecordLimit(t *testing.T) {
	spec := autoColumnsSpec(t, `{"from": "firstRowKeys", "records": {"keys": "columns"}}`, `, "limit": 4, "recordLimit": 2`)
	if msg := ValidateSectionRecordLimit(spec.Emit.Sections[0]); msg != "" {
		t.Fatal(msg)
	}
	doc := runAutoColumns(t, spec, `{"rows": [{"a": 1}, {"a": 2}, {"a": 3}, {"a": 4}, {"a": 5}]}`)
	if !strings.Contains(doc.Markdown, "| 1 |\n| 2 |\n| 3 |\n| 4 |") || strings.Contains(doc.Markdown, "| 5 |") {
		t.Fatalf("markdown:\n%s", doc.Markdown)
	}
	if len(doc.Records) != 2 || doc.Records[1]["a"] != "2" {
		t.Fatalf("records %v", doc.Records)
	}
	spec.Emit.Sections[0].AutoColumns.Records = nil
	if msg := ValidateSectionRecordLimit(spec.Emit.Sections[0]); msg == "" {
		t.Fatal("recordLimit without autoColumns records must be rejected")
	}
}

// TestAutoColumnsRecordsKeepEmpty covers `autoColumns.records.keepEmpty` (DSL v2 batch 18): a rendered row with
// no value still emits `{}`, so records stay aligned with the table rows (and count toward recordLimit).
func TestAutoColumnsRecordsKeepEmpty(t *testing.T) {
	body := `{"rows": [{"a": 1}, {"a": null}, {"a": {"o": 1}}, {"a": 4}]}`
	plain := runAutoColumns(t, autoColumnsSpec(t, `{"from": "firstRowKeys", "records": {"keys": "columns"}}`, ""), body)
	if len(plain.Records) != 2 {
		t.Fatalf("records without keepEmpty: %v", plain.Records)
	}
	kept := runAutoColumns(t, autoColumnsSpec(t, `{"from": "firstRowKeys", "records": {"keys": "columns", "keepEmpty": true}}`, `, "recordLimit": 3`), body)
	if len(kept.Records) != 3 || len(kept.Records[1]) != 0 || len(kept.Records[2]) != 0 || kept.Records[0]["a"] != "1" {
		t.Fatalf("records with keepEmpty: %v", kept.Records)
	}
}

// TestAutoColumnsDocumentOrderWideRow keeps the document-order key list inside MaxAutoColumnsRowKeys and the
// table inside maxCols on a row wider than both.
func TestAutoColumnsDocumentOrderWideRow(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"rows": [{`)
	for i := 0; i < 700; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `"k%s%03d": 1`, strings.Repeat("x", i%7), i)
	}
	sb.WriteString(`}]}`)
	keys := autoColumnsDocumentKeys(map[string]any{"a": 1}, []string{"a", "a", "b"}, nil)
	if len(keys) != 1 || keys[0] != "a" {
		t.Fatalf("keys %v", keys)
	}
	doc := runAutoColumns(t, autoColumnsSpec(t, `{"from": "firstRowKeys", "order": "document", "maxCols": 32}`, ""), sb.String())
	header, _, _ := strings.Cut(strings.SplitN(doc.Markdown, "\n\n", 3)[2], "\n")
	if cols := strings.Count(header, " | ") + 1; cols != 32 || !strings.HasPrefix(header, "| k000 | kx001 |") {
		t.Fatalf("header %q (%d cols)", header, cols)
	}
}
