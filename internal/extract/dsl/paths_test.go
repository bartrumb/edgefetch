package dsl

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// PRIMITIVES-RFC P5: negative indices, `[*]` fan-out, and the `*` map-key segment.

func decodeP5(t *testing.T, raw string) any {
	t.Helper()
	v, ok := decodeBoundedJSON([]byte(raw), MaxJSONBytes, MaxJSONDepth, 1<<20)
	if !ok {
		t.Fatalf("bad JSON fixture: %s", raw)
	}
	return v
}

func TestGetByDotPathP5(t *testing.T) {
	doc := decodeP5(t, `{
		"items": [{"t": "a", "tags": ["x", "y"]}, {"u": 1}, {"t": "b", "tags": ["z"]}],
		"grid": [{"rows": [{"c": 1}, {"c": 2}]}, {"rows": [{"c": 3}]}],
		"nested": [[1, 2], [3], 4, null],
		"apps": {"620": {"data": {"name": "Portal 2"}}, "400": {"data": {"name": "Portal"}}},
		"one": {"620": {"success": true}},
		"star": {"*": {"x": "literal"}, "a": {"x": "first"}},
		"empty": {},
		"emptyArr": [],
		"series": [{"value": [{"v": "1.0"}, {"v": "2.5"}]}]
	}`)
	cases := []struct {
		path string
		want any
	}{
		// Negative indices.
		{"items[-1].t", "b"},
		{"items.-1.t", "b"},
		{"items[-3].t", "a"},
		{"items[-4].t", nil},
		{"items.-4", nil},
		{"series[0].value[-1].v", "2.5"},
		{"series.0.value.-1.v", "2.5"},
		{"emptyArr[-1]", nil},
		// Fan-out: nil element results are dropped; array results flatten one level.
		{"items[*].t", []any{"a", "b"}},
		{"items[*].tags", []any{"x", "y", "z"}},
		{"items[*].tags[-1]", []any{"y", "z"}},
		{"grid[*].rows[*].c", []any{json.Number("1"), json.Number("2"), json.Number("3")}},
		{"nested[*]", []any{json.Number("1"), json.Number("2"), json.Number("3"), json.Number("4")}},
		{"items[*].missing", nil},
		{"emptyArr[*]", nil},
		{"apps[*]", nil}, // fan-out over an object is not an array
		// `*` map segment: first key in sorted order; a literal "*" key wins.
		{"apps.*.data.name", "Portal"},
		{"one.*.success", true},
		{"star.*.x", "literal"},
		{"star.*", map[string]any{"x": "literal"}},
		{"empty.*", nil},
		{"items.*", nil}, // `*` is a map segment, not an array wildcard
	}
	for _, tc := range cases {
		if got := GetByDotPath(doc, tc.path); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("GetByDotPath(%q) = %#v, want %#v", tc.path, got, tc.want)
		}
	}
}

func TestGetByDotPathFanOutBounds(t *testing.T) {
	// Three nested fan-outs: the third is beyond MaxPathFanOuts and yields nothing.
	deep := decodeP5(t, `{"a": [{"b": [{"c": [{"d": 1}]}]}]}`)
	if got := GetByDotPath(deep, "a[*].b[*].c[0].d"); !reflect.DeepEqual(got, []any{json.Number("1")}) {
		t.Fatalf("two fan-outs = %#v", got)
	}
	if got := GetByDotPath(deep, "a[*].b[*].c[*].d"); got != nil {
		t.Fatalf("three fan-outs = %#v, want nil", got)
	}

	// Results are capped at MaxPathFanOutResults, including flattened sub-arrays.
	big := make([]any, MaxPathFanOutResults+500)
	for i := range big {
		big[i] = map[string]any{"v": []any{strconv.Itoa(i), "dup"}}
	}
	got, ok := GetByDotPath(map[string]any{"rows": big}, "rows[*].v").([]any)
	if !ok || len(got) != MaxPathFanOutResults {
		t.Fatalf("fan-out len = %d, want cap %d", len(got), MaxPathFanOutResults)
	}
}

func TestValidatePathExpr(t *testing.T) {
	ok := []string{"", "a.b", "a[-1]", "a.-1.b", "*.data", "a[*].b", "a[*].b[*].c", "a[*]"}
	for _, p := range ok {
		if err := ValidatePathExpr(p); err != nil {
			t.Errorf("ValidatePathExpr(%q) = %v, want nil", p, err)
		}
	}
	bad := map[string]string{
		"a[*].b[*].c[*].d": "fan-outs",
		"a[*][*]":          "chains",
		"[*][*].x":         "chains",
	}
	for p, want := range bad {
		err := ValidatePathExpr(p)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ValidatePathExpr(%q) = %v, want error containing %q", p, err, want)
		}
	}
}

func TestFirstNonEmptyPathValue(t *testing.T) {
	cases := []struct {
		in, want any
	}{
		{"scalar", "scalar"},
		{nil, nil},
		{[]any{nil, "", "  ", map[string]any{}, []any{}, "x", "y"}, "x"},
		{[]any{nil, json.Number("0")}, json.Number("0")},
		{[]any{false}, false},
		{[]any{"", map[string]any{"k": 1}}, map[string]any{"k": 1}},
		{[]any{"", nil}, nil},
	}
	for _, tc := range cases {
		if got := FirstNonEmptyPathValue(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("FirstNonEmptyPathValue(%#v) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
}

// TestP5FanOutConsumers pins which consumers take the whole fan-out list and which take the first value.
func TestP5FanOutConsumers(t *testing.T) {
	raw := `{
		"source": {"kind": "json"},
		"vars": {
			"first":   {"paths": ["scores[*].cvss.baseScore"]},
			"joined":  {"paths": ["scores[*].cvss.baseScore"], "join": ", "},
			"n":       {"paths": ["scores[*].cvss.baseScore"], "steps": [{"op": "count"}]},
			"total":   {"paths": ["scores[*].cvss.baseScore"], "steps": [{"op": "sum"}]},
			"urls":    {"paths": ["connections[*].deploymentUrl"], "join": " "},
			"last":    {"paths": ["history[-1].status"]},
			"appName": {"paths": ["apps.*.data.name"]}
		},
		"emit": {
			"titleTemplate": "{appName}",
			"bullets": [
				{"label": "First", "template": "{first}"},
				{"label": "All", "template": "{joined}"},
				{"label": "Count", "template": "{n}"},
				{"label": "Sum", "template": "{total}"},
				{"label": "Last", "template": "{last}"}
			],
			"linksVars": ["urls"],
			"recordFields": {"title": "{appName}"},
			"recordTypes": {
				"scores": {"type": "array", "path": "scores[*].cvss.baseScore"},
				"topScore": {"type": "number", "path": "scores[*].cvss.baseScore"}
			},
			"sections": [{
				"heading": "Products",
				"arrayPath": "products",
				"columns": [{"header": "Name", "paths": ["name"]}, {"header": "Version", "paths": ["branches[*].version"]}]
			}]
		}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	body := `{
		"scores": [{"cvss": {}}, {"cvss": {"baseScore": 7.5}}, {"cvss": {"baseScore": 9.8}}],
		"connections": [{"deploymentUrl": "https://a.example/mcp"}, {"type": "stdio"}, {"deploymentUrl": "https://b.example/mcp"}],
		"history": [{"status": "draft"}, {"status": "final"}],
		"apps": {"620": {"data": {"name": "Portal 2"}}},
		"products": [{"name": "Widget", "branches": [{"version": ""}, {"version": "2.1"}]}]
	}`
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute failed")
	}
	for _, want := range []string{
		"# Portal 2",
		"- **First**: 7.5",
		"- **All**: 7.5, 9.8",
		"- **Count**: 2",
		"- **Sum**: 17.3",
		"- **Last**: final",
		"| Widget | 2.1 |",
	} {
		if !strings.Contains(doc.Markdown, want) {
			t.Errorf("markdown missing %q:\n%s", want, doc.Markdown)
		}
	}
	if wantLinks := []string{"https://a.example/mcp", "https://b.example/mcp"}; !reflect.DeepEqual(doc.Links, wantLinks) {
		t.Errorf("links = %#v, want %#v", doc.Links, wantLinks)
	}
	if len(doc.Records) != 1 {
		t.Fatalf("records = %#v", doc.Records)
	}
	rec := doc.Records[0]
	if !reflect.DeepEqual(rec["scores"], []any{7.5, 9.8}) {
		t.Errorf("scores record = %#v", rec["scores"])
	}
	if rec["topScore"] != 7.5 {
		t.Errorf("topScore record = %#v", rec["topScore"])
	}
}
