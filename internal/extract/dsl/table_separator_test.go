package dsl

import (
	"strings"
	"testing"
)

func tableSeparatorSpec(sep string, groupBy *GroupBySpec) Spec {
	return Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Emit: EmitSpec{
			TitleTemplate: "Meetings",
			Sections: []SectionSpec{{
				Heading:        "Upcoming",
				ArrayPath:      "items",
				GroupBy:        groupBy,
				TableSeparator: sep,
				Columns: []TableColumnSpec{
					{Header: "Meeting", Paths: []string{"name"}},
					{Header: "Date", Paths: []string{"date"}},
				},
			}},
		},
	}
}

const tableSeparatorPayload = `{"items":[{"name":"Council","date":"2026-01-05","body":"A"},{"name":"Planning","date":"2026-01-06","body":"B"}]}`

func TestSectionTableSeparatorDefaultIsSpaced(t *testing.T) {
	doc, ok := Execute(tableSeparatorSpec("", nil), Input{Body: tableSeparatorPayload, URL: "https://example.com/m"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute failed")
	}
	want := "| Meeting | Date |\n| --- | --- |\n| Council | 2026-01-05 |\n| Planning | 2026-01-06 |"
	if !strings.Contains(doc.Markdown, want) {
		t.Fatalf("default separator changed; markdown:\n%s", doc.Markdown)
	}
}

func TestSectionTableSeparatorCompact(t *testing.T) {
	doc, ok := Execute(tableSeparatorSpec(TableSeparatorCompact, nil), Input{Body: tableSeparatorPayload, URL: "https://example.com/m"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute failed")
	}
	want := "| Meeting | Date |\n|---|---|\n| Council | 2026-01-05 |\n| Planning | 2026-01-06 |"
	if !strings.Contains(doc.Markdown, want) {
		t.Fatalf("compact separator missing; markdown:\n%s", doc.Markdown)
	}
	if strings.Contains(doc.Markdown, "| --- |") {
		t.Fatalf("compact table still has a spaced separator:\n%s", doc.Markdown)
	}
}

func TestSectionTableSeparatorCompactGroupBy(t *testing.T) {
	doc, ok := Execute(tableSeparatorSpec(TableSeparatorCompact, &GroupBySpec{Field: "body", MaxGroups: 5}), Input{Body: tableSeparatorPayload, URL: "https://example.com/m"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute failed")
	}
	if got := strings.Count(doc.Markdown, "|---|---|"); got != 2 {
		t.Fatalf("want 2 compact separators (one per group), got %d:\n%s", got, doc.Markdown)
	}
	if strings.Contains(doc.Markdown, "| --- |") {
		t.Fatalf("grouped compact table still has a spaced separator:\n%s", doc.Markdown)
	}
}

func TestFormatGFMTableSepMatchesLegacyHelper(t *testing.T) {
	headers := []string{"A", "B"}
	rows := [][]string{{"1", ""}, {"", "2"}}
	empty := "-"
	colEmpty := []*string{nil, &empty}
	if got, want := formatGFMTableSep(headers, rows, colEmpty, ""), formatGFMTableWithEmpty(headers, rows, colEmpty); got != want {
		t.Fatalf("default separator diverged from formatGFMTableWithEmpty:\ngot:  %q\nwant: %q", got, want)
	}
	compact := formatGFMTableSep(headers, rows, colEmpty, TableSeparatorCompact)
	if !strings.HasPrefix(compact, "| A | B |\n|---|---|\n") {
		t.Fatalf("compact table header/separator wrong: %q", compact)
	}
}
