package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func b54Push(s string) string {
	raw, _ := json.Marshal(s)
	return `<script>self.__next_f.push([1,` + string(raw) + `])</script>`
}

// TestNextFlightObjects: the data of a Next.js page is one stream cut into pushes. A long text stands in a row of its own,
// and the object only names that row.
func TestNextFlightObjects(t *testing.T) {
	spec := HTMLJSObjectSpec{NextFlight: true, Locate: []JSObjectLocator{{Anchor: `"post"`, Assign: true}}}
	text := "<p>Long text, with 1a:T3,abc inside and é.</p>"
	page := `<html><script>self.__next_f.push([0])</script>` +
		b54Push(`2:["$","div",null,{"post":{"title":"One","bo`) + b54Push(`dy":"$1a","price":"$$5","gone":"$undefined","lost":"$ff","n":7}}]`+"\n"+`1a:T2f,`) +
		b54Push(text+`3:{"x":1}`) + `</html>`
	got, _ := readJSValue(page, spec).(map[string]any)
	want := map[string]any{"title": "One", "body": text, "price": "$5", "gone": nil, "lost": nil}
	for k, v := range want {
		if got == nil || got[k] != v {
			t.Errorf("%s = %#v, want %#v", k, got[k], v)
		}
	}
	for name, bad := range map[string]string{
		"no stream":       `<html><script>var a = {"post":{"title":"One"}}</script></html>`,
		"open string":     `<script>self.__next_f.push([1,"{\"post\":{\"title\":\"One\"}}`,
		"other push kind": `<script>self.__next_f.push([2,"{\"post\":{\"title\":\"One\"}}"])</script>`,
	} {
		if v := readJSValue(bad, spec); v != nil {
			t.Errorf("%s: read %v", name, v)
		}
	}
}

// TestJSONParseArgument: a page can write its state as JSON.parse('...').
func TestJSONParseArgument(t *testing.T) {
	spec := HTMLJSObjectSpec{Locate: []JSObjectLocator{{Anchor: "window.__STATE__", Assign: true}}}
	for src, want := range map[string]string{
		`window.__STATE__ = JSON.parse('{\"a\":\"it\'s \\\"x\\\" {\"}');`: `it's "x" {`,
		`window.__STATE__ = JSON.parse("{\"a\":\"b\"}");`:                 "b",
	} {
		got, _ := readJSValue("<script>"+src+"</script>", spec).(map[string]any)
		if got["a"] != want {
			t.Errorf("%s: %#v", src, got)
		}
	}
	for _, src := range []string{`window.__STATE__ = JSON.parse(other);`, `window.__STATE__ = JSON.parse('{"a":1}`, `window.__STATE__ = JSON.parse('');`, `window.__STATE__ = JSON.parse('[1]');`} {
		if v := readJSValue("<script>"+src+"</script>", spec); v != nil {
			t.Errorf("%s: read %v", src, v)
		}
	}
}

// TestUnnestObjectValues: an object keyed by id gives one row for each object, with the key. Beside arrays an object is
// something else (an error, a summary) and gives none.
func TestUnnestObjectValues(t *testing.T) {
	rows := applyUnnestStage([]map[string]any{{"posts": map[string]any{
		"b": map[string]any{"title": "Two"}, "a": map[string]any{"title": "One"}, "c": map[string]any{}, "d": "text",
	}}}, UnnestSpec{ChildPath: "posts", KeyField: "slug"})
	if len(rows) != 2 || rows[0]["title"] != "One" || rows[0]["slug"] != "a" || rows[1]["slug"] != "b" {
		t.Errorf("rows = %v", rows)
	}
	rows = applyUnnestStage([]map[string]any{{"days": map[string]any{
		"2024-01": []any{map[string]any{"n": 1.0}}, "error": map[string]any{"code": 404.0},
	}}}, UnnestSpec{ChildPath: "days", KeyField: "day"})
	if len(rows) != 1 || rows[0]["day"] != "2024-01" {
		t.Errorf("rows beside arrays = %v", rows)
	}
}

// TestJSONLDQuoteRepair: JSON-LD with a bare quote or line break inside a text can still be read. Valid JSON stays as it is.
func TestJSONLDQuoteRepair(t *testing.T) {
	page := "<script type=\"application/ld+json\">{\"@type\":\"Thing\",\"name\":\"Group \"C\" retirement\",\n \"tags\":[\"x\"],\"note\":\"line1\nline2\"}</script>"
	got := extractJSONLDObjectsOpts(page, 10, false, "")
	if len(got) != 1 || got[0]["name"] != `Group "C" retirement` || got[0]["note"] != "line1\nline2" {
		t.Errorf("got %v", got)
	}
	for _, valid := range []string{`{"a":"b","c":[1,2,{"d":"e \" f"}]}`, `{ "a" : "x\\" , "b" : [ "y" ] }`} {
		if r := repairJSONQuotes(valid); r != valid {
			t.Errorf("valid JSON changed: %s", r)
		}
	}
}

// TestMarkdownInListItem: the blocks of an item stay inside the item.
func TestMarkdownInListItem(t *testing.T) {
	for in, want := range map[string]string{
		"One.\n\nTwo.":          "One.\n\n  Two.",
		"- a\n- b":              "\n\n  - a\n  - b",
		"> quoted":              "\n\n  > quoted",
		"2. x":                  "\n\n  2. x",
		"2.5 mm":                "2.5 mm",
		"Run:\n\n```\na\n```":   "Run:\n\n  `a`",
		" \r\n ":                "",
		"-5 degrees\nand lower": "-5 degrees\n  and lower",
	} {
		if got := indentMarkdownInListItem(in, "  "); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
	doc := b52Execute(t, `{"source":{"kind":"json"},"emit":{"titleTemplate":"T","sections":[{"arrayPath":"steps","requireItemVar":"text","listStyle":"ordered",
		"groupBy":{"field":"part","headingTemplate":"{group}"},"itemVars":{"text":{"paths":["text"],"markdownFormatted":true}},"itemTemplate":"{text}"}]}}`,
		`{"steps":[{"part":"Cut","text":"Cut it.\n\n- once\n- twice"},{"part":"Cut","text":"Wait."},{"part":"Glue","text":"Glue it."}]}`, ExecuteOptions{})
	for _, want := range []string{"1. Cut it.\n\n   - once\n   - twice\n", "2. Wait.", "### Glue\n\n1. Glue it."} {
		if !strings.Contains(doc.Markdown, want) {
			t.Errorf("missing %q in:\n%s", want, doc.Markdown)
		}
	}
}

// TestTypedHeadingStaysText: with cssHtmlToMdQuotes, "# Title" that a person typed is text, outside code.
func TestTypedHeadingStaysText(t *testing.T) {
	doc := b53Posts(t, `{"cssHtmlToMd":[".b"],"cssHtmlToMdQuotes":true}`, `<!doctype html><html><body><article><div class="b"><p># Title</p><p>#tag</p><p>#</p><p>####### seven</p></div></article></body></html>`)
	if want := "\\# Title\n\n#tag\n\n#\n\n####### seven"; !strings.Contains(doc.Markdown, want) {
		t.Errorf("got:\n%s", doc.Markdown)
	}
}
