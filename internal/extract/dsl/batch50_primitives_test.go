package dsl

import (
	"strings"
	"testing"
	"time"
)

func TestJSObjectsScriptTag(t *testing.T) {
	read := func(body string, requirePaths ...string) string {
		spec := HTMLJSObjectSpec{RequirePaths: requirePaths, Locate: []JSObjectLocator{{Anchor: "data-product", ScriptTag: true, MaxOccurrences: 3}}}
		title, _ := readJSObject(body, spec)["title"].(string)
		return title
	}
	for _, c := range []struct{ name, body, want string }{
		{"json type", `<script type="application/json" data-product-json>{"title":"A </b>"}</script>`, "A </b>"},
		{"no type, upper case", `<SCRIPT DATA-PRODUCT>{"title":"A"}</SCRIPT>`, "A"},
		{"anchor in the script text only", `<script type="application/json">{"title":"data-product"}</script>`, ""},
		{"anchor on another element", `<div data-product></div><script type="application/json">{"title":"A"}</script>`, ""},
		{"not JSON by type", `<script type="text/x-template" data-product>{"title":"A"}</script>`, ""},
		{"broken JSON, then good", `<script data-product>{"title":</script><script data-product>{"title":"B"}</script>`, "B"},
		{"a list is not an object", `<script data-product>[{"title":"A"}]</script>`, ""},
		{"fourth element is past maxOccurrences", strings.Repeat(`<script data-product>{}</script>`, 3) + `<script data-product>{"title":"D"}</script>`, ""},
		{"unclosed", `<script data-product>{"title":"A"}`, ""},
	} {
		if got := read(c.body); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	two := `<script data-product>{"title":" ","id":1}</script><script data-product>{"product":{"title":"x"},"title":"B"}</script>`
	if got := read(two, "title"); got != "B" {
		t.Errorf("requirePaths must skip an object with a blank title, got %q", got)
	}
}

func TestJSObjectsRequirePaths(t *testing.T) {
	body := `var meta = {"page":{}}; var meta = {"product":{"variants":[]}}; var meta = {"product":{"variants":[{"id":1}]}};`
	spec := HTMLJSObjectSpec{RequirePaths: []string{"nothing", "product.variants"}, Locate: []JSObjectLocator{{Anchor: "var meta", Assign: true, MaxOccurrences: 4}}}
	if got := GetByDotPath(readJSObject(body, spec), "product.variants[0].id"); ScalarToString(got) != "1" {
		t.Errorf("want the object whose list has items, got %v", got)
	}
	spec.RequirePaths = []string{"product.title"}
	if got := readJSObject(body, spec); got != nil {
		t.Errorf("no object has a title, got %v", got)
	}
}

// Crafted pages must not make the script search read the same text again and again.
func TestJSObjectsScriptTagIsLinear(t *testing.T) {
	spec := HTMLJSObjectSpec{Locate: []JSObjectLocator{{Anchor: "data-product", ScriptTag: true, MaxOccurrences: 8}}}
	for name, unit := range map[string]string{"unclosed": "<script data-product>{", "quotes": `<script a="`, "other scripts": "<script>x</script>", "empty": "<script data-x></script>"} {
		start := time.Now()
		readJSObject(strings.Repeat(unit, (2<<20)/len(unit)), spec)
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("%s: %v for 2 MiB", name, d)
		}
	}
}
