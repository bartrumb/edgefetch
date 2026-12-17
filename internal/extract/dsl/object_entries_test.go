package dsl

import (
	"encoding/json"
	"reflect"
	"testing"
)

// PRIMITIVES-RFC P24: `objectEntries.valueField` turns scalar map entries into {key, value} rows.

func TestObjectEntriesValueField(t *testing.T) {
	root := map[string]any{"m": map[string]any{
		"zeta":  "last",
		"alpha": "first",
		"num":   json.Number("42"),
		"flag":  true,
		"obj":   map[string]any{"x": "y"},
		"arr":   []any{"a"},
		"null":  nil,
	}}
	rows, total := extractObjectEntries(root, &ObjectEntriesSpec{Paths: []string{"m"}, ValueField: "value"})
	want := []map[string]any{
		{"key": "alpha", "value": "first"},
		{"key": "flag", "value": true},
		{"key": "num", "value": json.Number("42")},
		{"key": "obj", "x": "y"},
		{"key": "zeta", "value": "last"},
	}
	if total != 7 || !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows %v (total %d), want %v (total 7)", rows, total, want)
	}
	rows, _ = extractObjectEntries(root, &ObjectEntriesSpec{Paths: []string{"m"}})
	if len(rows) != 1 || rows[0]["key"] != "obj" {
		t.Fatalf("without valueField only object entries are rows, got %v", rows)
	}
	rows, _ = extractObjectEntries(root, &ObjectEntriesSpec{Paths: []string{"m"}, KeyField: "label", ValueField: "text"})
	if rows[0]["label"] != "alpha" || rows[0]["text"] != "first" {
		t.Fatalf("custom fields: got %v", rows[0])
	}
}

func TestObjectEntriesValueFieldOverDLKv(t *testing.T) {
	raw := `{
		"source": {"kind": "html", "html": {"dlKv": {"facts": {"css": "dl"}}}},
		"emit": {
			"titleTemplate": "T",
			"sections": [{"objectEntries": {"paths": ["facts"], "valueField": "value"}, "limit": 2,
				"itemTemplate": "**{key}**: {value}"}]
		}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	if msg := ValidateObjectEntries(spec.Emit.Sections[0].ObjectEntries); msg != "" {
		t.Fatal(msg)
	}
	html := `<html><body><dl><dt>Status:</dt><dd>Active</dd><dt>EIN</dt><dd>12-3456789</dd><dt>City</dt><dd>Springfield</dd></dl></body></html>`
	doc, ok := Execute(spec, Input{Body: html, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute rejected the dl page")
	}
	if want := "# T\n\n- **city**: Springfield\n- **ein**: 12-3456789"; doc.Markdown != want {
		t.Fatalf("markdown %q, want %q", doc.Markdown, want)
	}
}

func TestValidateObjectEntries(t *testing.T) {
	for _, tc := range []struct {
		oe   *ObjectEntriesSpec
		want string
	}{
		{nil, ""},
		{&ObjectEntriesSpec{Paths: []string{"m"}}, ""},
		{&ObjectEntriesSpec{Paths: []string{"m"}, ValueField: "value"}, ""},
		{&ObjectEntriesSpec{Paths: []string{"m"}, ValueField: "key"}, "objectEntries.valueField must differ from keyField"},
		{&ObjectEntriesSpec{Paths: []string{"m"}, KeyField: "k", ValueField: "k"}, "objectEntries.valueField must differ from keyField"},
		{&ObjectEntriesSpec{Paths: []string{"m"}, ValueField: "v "}, "objectEntries.valueField must not have leading or trailing spaces"},
	} {
		if got := ValidateObjectEntries(tc.oe); got != tc.want {
			t.Errorf("%+v: got %q, want %q", tc.oe, got, tc.want)
		}
	}
}
