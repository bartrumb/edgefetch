package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func htmlFragmentSpec(t *testing.T, raw string) Spec {
	t.Helper()
	var spec Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	return spec
}

func jsonBody(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHTMLFragmentsSelectAllRows(t *testing.T) {
	spec := htmlFragmentSpec(t, `{
		"source": {"kind": "json", "json": {"htmlFragments": [{"path": "html", "selectAll": {
			"revs": {"css": ".rev", "fields": {
				"id": {"cssAttr": {"selector": ":scope", "attr": "data-id"}},
				"title": {"cssText": [".t"]}
			}},
			"widget": {"css": ".w", "maxItems": 1, "fields": {"avg": {"cssAttr": {"selector": ":scope", "attr": "data-avg"}}}}
		}}]}},
		"vars": {
			"avg": {"paths": ["widget.0.avg"]},
			"n": {"lenOf": "revs"},
			"firstTitle": {"paths": ["revs[*].title"]}
		},
		"emit": {
			"titleTemplate": "{firstTitle}",
			"bullets": [{"label": "Average", "template": "{avg}"}, {"label": "Count", "template": "{n}"}],
			"sections": [{"heading": "Reviews", "arrayPath": "revs", "itemTemplate": "{title}", "recordFields": {"id": "{id}", "title": "{title}"}}]
		}
	}`)
	body := jsonBody(t, map[string]any{
		"total": 2,
		"html": `<div class="w" data-avg="4.5"></div><div class="rev" data-id="r1"><h3 class="t">First &amp; best</h3></div>` +
			`<div class="rev" data-id="r2"><h3 class="t">Second <b>one</b></h3></div><script>alert(1)</script>`,
	})
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/reviews"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("expected a document")
	}
	if doc.Title != "First & best" {
		t.Fatalf("title %q", doc.Title)
	}
	for _, want := range []string{"**Average**: 4.5", "**Count**: 2", "- First & best", "- Second one"} {
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, doc.Markdown)
		}
	}
	if strings.Contains(doc.Markdown, "alert") {
		t.Fatalf("script text leaked: %s", doc.Markdown)
	}
	if len(doc.Records) != 2 || doc.Records[1]["id"] != "r2" {
		t.Fatalf("records %#v", doc.Records)
	}
}

func TestHTMLFragmentsKVTableKeepsDocumentOrder(t *testing.T) {
	spec := htmlFragmentSpec(t, `{
		"source": {"kind": "json", "json": {"htmlFragments": [{"path": "data.body", "tables": {"specs": {"css": "table", "mode": "kv"}}}]}},
		"emit": {"titleTemplate": "Specs", "kvTables": [{"heading": "Specs", "path": "specs", "includeRest": true}]}
	}`)
	body := jsonBody(t, map[string]any{"data": map[string]any{
		"body": `<table><tr><th>Zeta</th><td>1</td></tr><tr><th>Alpha</th><td>2</td></tr><tr><th>Mid</th><td>3</td></tr></table>`,
	}})
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("expected a document")
	}
	zeta, alpha, mid := strings.Index(doc.Markdown, "Zeta"), strings.Index(doc.Markdown, "Alpha"), strings.Index(doc.Markdown, "Mid")
	if zeta < 0 || alpha < 0 || mid < 0 || !(zeta < alpha && alpha < mid) {
		t.Fatalf("kv rows not in document order:\n%s", doc.Markdown)
	}
}

func TestHTMLFragmentsSkipsNonStringAndKeepsRoot(t *testing.T) {
	frags := []HTMLFragmentSpec{{Path: "html", SelectAll: map[string]HTMLSelectAllSpec{
		"rows": {CSS: "li", Fields: map[string]HTMLFieldReadSpec{"t": {CSSText: []string{":scope"}}}},
	}}}
	for _, root := range []map[string]any{
		{"html": map[string]any{"x": "<li>a</li>"}},
		{"html": 42},
		{"html": "   "},
		{},
	} {
		out := applyHTMLFragments(root, frags, Input{URL: "https://example.com/"}, ExecuteOptions{}, nil)
		if _, has := out["rows"]; has {
			t.Fatalf("non-string or blank path wrote an output: %#v", out)
		}
	}
	root := map[string]any{"html": "<ul><li>a</li><li>b</li></ul>", "rows": "kept?"}
	out := applyHTMLFragments(root, frags, Input{URL: "https://example.com/"}, ExecuteOptions{}, nil)
	if root["rows"] != "kept?" {
		t.Fatal("applyHTMLFragments wrote into the caller's root object")
	}
	rows, _ := out["rows"].([]any)
	if len(rows) != 2 {
		t.Fatalf("rows %#v", out["rows"])
	}
}

func TestHTMLFragmentsByteBudget(t *testing.T) {
	// The first fragment spends the whole per-spec budget, so the second one is never parsed.
	big := "<p>x</p>" + strings.Repeat(" ", MaxHTMLFragmentBytes)
	frags := []HTMLFragmentSpec{
		{Path: "a", MaxBytes: MaxHTMLFragmentBytes, SelectAll: map[string]HTMLSelectAllSpec{"first": {CSS: "p", Fields: map[string]HTMLFieldReadSpec{"t": {CSSText: []string{":scope"}}}}}},
		{Path: "b", SelectAll: map[string]HTMLSelectAllSpec{"second": {CSS: "p", Fields: map[string]HTMLFieldReadSpec{"t": {CSSText: []string{":scope"}}}}}},
	}
	out := applyHTMLFragments(map[string]any{"a": big, "b": "<p>y</p>"}, frags, Input{}, ExecuteOptions{}, nil)
	if rows, _ := out["first"].([]any); len(rows) != 1 {
		t.Fatalf("first fragment: %#v", out["first"])
	}
	if _, has := out["second"]; has {
		t.Fatal("second fragment ran after the byte budget was spent")
	}
	// maxBytes cuts the fragment: content past the prefix is not selected.
	cut := []HTMLFragmentSpec{{Path: "a", MaxBytes: 16, SelectAll: map[string]HTMLSelectAllSpec{"p": {CSS: "p", Fields: map[string]HTMLFieldReadSpec{"t": {CSSText: []string{":scope"}}}}}}}
	out = applyHTMLFragments(map[string]any{"a": "<p>one</p>" + strings.Repeat(" ", 32) + "<p>two</p>"}, cut, Input{}, ExecuteOptions{}, nil)
	if rows, _ := out["p"].([]any); len(rows) != 1 {
		t.Fatalf("maxBytes prefix: %#v", out["p"])
	}
}

func TestHTMLFragmentsMarkdownField(t *testing.T) {
	spec := htmlFragmentSpec(t, `{
		"source": {"kind": "json", "json": {"htmlFragments": [{"path": "html", "selectAll": {
			"items": {"css": "article", "fields": {"md": {"cssHtmlToMd": [":scope"]}}}
		}}]}},
		"emit": {"titleTemplate": "T", "sections": [{"heading": "Items", "arrayPath": "items", "itemBlockTemplate": "{md}"}]}
	}`)
	body := jsonBody(t, map[string]any{"html": `<article><p>Hello <strong>world</strong></p></article>`})
	var calls int
	opts := ExecuteOptions{HTMLToMarkdown: func(fragment, baseURL string) (string, []string) {
		calls++
		return "Hello **world**", nil
	}}
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, opts)
	if !ok || doc == nil {
		t.Fatal("expected a document")
	}
	if calls == 0 || !strings.Contains(doc.Markdown, "Hello **world**") {
		t.Fatalf("cssHtmlToMd not applied (calls=%d):\n%s", calls, doc.Markdown)
	}
}

func TestValidateHTMLFragmentsAcceptsEmpty(t *testing.T) {
	if msg := ValidateHTMLFragments(nil); msg != "" {
		t.Fatal(msg)
	}
}
