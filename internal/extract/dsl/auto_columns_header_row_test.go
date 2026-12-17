package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

// PRIMITIVES-RFC P23: `autoColumns.from: headerRow` reads the column labels from the first row of a positional
// (`col0..colN`) table and renders the rest; `skipEmptyRows` drops rows whose rendered cells are all empty
// before `limit` counts them.

func TestAutoColumnsHeaderRow(t *testing.T) {
	body := `{"rows": [
		{"col0": "Name", "col1": "", "col2": "Score [pts]", "col3": "Extra"},
		{"col0": "Ann", "col1": "x", "col2": "10"},
		{"col0": "", "col1": "", "col2": ""},
		{"col0": "Bob", "col2": "7", "col3": "spill"},
		{"col0": "Cy", "col1": "z", "col2": "3"}
	]}`
	cases := []struct {
		name, ac, want string
	}{
		{
			name: "labels, blank label fallback, maxCols and skipEmptyRows under limit",
			ac:   `{"from": "headerRow", "maxCols": 3, "headerFallback": "Col {n}", "skipEmptyRows": true}, "limit": 2`,
			want: "## Rows (2 of 4)\n\n| Name | Col 2 | Score \\[pts\\] |\n| --- | --- | --- |\n| Ann | x | 10 |\n| Bob | - | 7 |",
		},
		{
			name: "without skipEmptyRows the empty row renders and counts",
			ac:   `{"from": "headerRow", "maxCols": 3}, "limit": 2`,
			want: "## Rows (2 of 4)\n\n| Name | col1 | Score \\[pts\\] |\n| --- | --- | --- |\n| Ann | x | 10 |\n| - | - | - |",
		},
		{
			name: "every header column, cells truncated",
			ac:   `{"from": "headerRow", "cellMaxChars": 2, "skipEmptyRows": true}`,
			want: "## Rows (3 of 4)\n\n| Name | col1 | Score \\[pts\\] | Extra |\n| --- | --- | --- | --- |\n| An | x | 10 | - |\n| Bo | - | 7 | sp |\n| Cy | z | 3 | - |",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := runAutoColumns(t, autoColumnsSpec(t, tc.ac, ""), body)
			if got := sectionBody(doc.Markdown); got != tc.want {
				t.Fatalf("markdown:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestAutoColumnsHeaderRowEdges(t *testing.T) {
	spec := autoColumnsSpec(t, `{"from": "headerRow", "skipEmptyRows": true}`, "")
	for _, body := range []string{
		`{"rows": []}`,
		`{"rows": [{"col0": "Only", "col1": "Header"}]}`,
		`{"rows": [{"col0": "A"}, {"col0": ""}]}`,
	} {
		doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
		if ok && doc != nil && strings.Contains(doc.Markdown, "|") {
			t.Errorf("%s: want no table, got %q", body, doc.Markdown)
		}
	}
}

func TestAutoColumnsHeaderRowFromHTMLTable(t *testing.T) {
	raw := `{
		"source": {"kind": "html", "html": {"tables": {"grid": {"css": "table", "hasHeader": false}}}},
		"emit": {
			"titleTemplate": "T",
			"sections": [{"arrayPath": "grid", "limit": 25,
				"autoColumns": {"from": "headerRow", "maxCols": 6, "headerMaxChars": 80, "cellMaxChars": 140, "headerFallback": "Col {n}", "skipEmptyRows": true}}]
		}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	html := `<html><body><table><tr><th>Color</th><th></th><th>Range</th></tr>` +
		`<tr><td>Green</td><td>Good</td><td>0 to 50</td></tr><tr><td></td><td></td><td></td></tr>` +
		`<tr><td>Red <b>hot</b></td><td>Unhealthy</td><td>151 to 200</td></tr></table></body></html>`
	doc, ok := Execute(spec, Input{Body: html, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute rejected the table page")
	}
	want := "| Color | Col 2 | Range |\n| --- | --- | --- |\n| Green | Good | 0 to 50 |\n| Red hot | Unhealthy | 151 to 200 |"
	if !strings.Contains(doc.Markdown, want) {
		t.Fatalf("markdown:\n%s\nwant table:\n%s", doc.Markdown, want)
	}
}

// sectionBody drops the "# T" title block.
func sectionBody(md string) string {
	return strings.TrimPrefix(md, "# T\n\n")
}
