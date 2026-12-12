package dsl

import (
	"reflect"
	"strings"
	"testing"
)

func tableFirstCells(t *testing.T, page string, spec HTMLTableSpec) []string {
	t.Helper()
	noHeader := false
	spec.HasHeader = &noHeader
	val, _ := evalHTMLTable(parseHTMLDoc(page, 0), spec)
	var out []string
	for _, r := range val.([]any) {
		out = append(out, r.(map[string]any)["col0"].(string))
	}
	return out
}

func TestHTMLTableWithinFirstMinRowsNth(t *testing.T) {
	tbl := func(cells ...string) string {
		return "<table><tr><td>" + strings.Join(cells, "</td><td>x</td></tr><tr><td>") + "</td><td>x</td></tr></table>"
	}
	page := "<body>" + tbl("layout", "layout2") + "<main>" + tbl("stub") + tbl("a1", "a2") + tbl("b1", "b2") +
		"<table><tr><td>narrow</td></tr></table></main></body>"
	main := []string{"main", "article"}
	for _, c := range []struct {
		name string
		spec HTMLTableSpec
		want []string
	}{
		{"first in document order", HTMLTableSpec{CSS: "main table, table"}, []string{"layout", "layout2"}},
		{"first container wins", HTMLTableSpec{WithinFirst: main}, []string{"stub"}},
		{"missing container searches the page", HTMLTableSpec{WithinFirst: []string{"article"}}, []string{"layout", "layout2"}},
		{"stub skipped", HTMLTableSpec{WithinFirst: main, MinRows: 2}, []string{"a1", "a2"}},
		{"second real table", HTMLTableSpec{WithinFirst: main, MinRows: 2, Nth: 2}, []string{"b1", "b2"}},
		{"no third real table", HTMLTableSpec{WithinFirst: main, MinRows: 2, Nth: 3}, nil},
		{"all tables drop narrow rows", HTMLTableSpec{WithinFirst: main, AllTables: true, MinCols: 2}, []string{"stub", "a1", "a2", "b1", "b2"}},
	} {
		if got := tableFirstCells(t, page, c.spec); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHTMLTableEntriesShareOneScan(t *testing.T) {
	doc := parseHTMLDoc("<body>"+strings.Repeat("<i></i>", 5000)+"</body>", 0)
	evalHTMLTable(doc, HTMLTableSpec{MinRows: 2})
	after := doc.budget.remaining
	for n := 2; n <= 8; n++ {
		evalHTMLTable(doc, HTMLTableSpec{MinRows: 2, Nth: n})
	}
	if spent := after - doc.budget.remaining; spent != 0 {
		t.Errorf("later entries spent %d visits rescanning the page", spent)
	}
}
