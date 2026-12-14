package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func b52Execute(t *testing.T, rawSpec, body string, opts ExecuteOptions) *Document {
	t.Helper()
	var spec Spec
	if err := json.Unmarshal([]byte(rawSpec), &spec); err != nil {
		t.Fatalf("Unmarshal spec: %v", err)
	}
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/a"}, opts)
	if !ok || doc == nil {
		t.Fatal("Execute failed")
	}
	return doc
}

// TestUnnestScalarRows: with scalarRows a stage also keeps the strings, numbers and booleans of a child list, and a
// child that is one of them itself.
func TestUnnestScalarRows(t *testing.T) {
	const body = `{"parts":[{"name":"Dough","steps":["Mix.",{"text":"Rest."},null,["Skip."]]},{"name":"Baking","steps":"Bake."}]}`
	spec := func(scalar string) string {
		return `{"source":{"kind":"json"},"collections":{"rows":{"arrayPath":"parts","unnest":[{"childPath":"steps","parentFields":{"part":"name"}` + scalar + `}]}},
			"emit":{"titleTemplate":"T","sections":[{"arrayPath":"rows","itemVars":{"s":{"paths":["_value","text"]}},"columns":[{"header":"Part","paths":["part"]},{"header":"Step","template":"{s}"}]}]}}`
	}
	if got := b52Execute(t, spec(`,"scalarRows":true`), body, ExecuteOptions{}).Markdown; !strings.Contains(got, "| Dough | Mix. |\n| Dough | Rest. |\n| Baking | Bake. |") || strings.Contains(got, "Skip") {
		t.Errorf("with scalarRows:\n%s", got)
	}
	if got := b52Execute(t, spec(""), body, ExecuteOptions{}).Markdown; !strings.Contains(got, "| Dough | Rest. |") || strings.Contains(got, "Mix") || strings.Contains(got, "Bake.") {
		t.Errorf("without scalarRows:\n%s", got)
	}
}

// TestCoalesceVarsKeepsBodyLinks: a var that picks a body by coalesceVars has the links of the body that it picks.
func TestCoalesceVarsKeepsBodyLinks(t *testing.T) {
	const page = `<!doctype html><html><head><title>T</title></head><body><main><p>Read the guide.</p></main></body></html>`
	opts := ExecuteOptions{ExtractMainMarkdownNoImages: func(_, _ string) (string, []string) {
		return "Read the [guide](https://example.com/guide).", []string{"https://example.com/guide"}
	}}
	doc := b52Execute(t, `{"source":{"kind":"html","html":{}},"vars":{"none":{"regexExtract":{"source":"raw","pattern":"(absent)","group":1}},"page":{"mainContentMd":true},"body":{"coalesceVars":["none","page"],"markdownFormatted":true}},
		"emit":{"titleTemplate":"T","preserveBodyLinksFromVar":"body","sections":[{"textVar":"body"}]}}`, page, opts)
	if len(doc.Links) != 1 || doc.Links[0] != "https://example.com/guide" {
		t.Errorf("links = %q\n%s", doc.Links, doc.Markdown)
	}
}
