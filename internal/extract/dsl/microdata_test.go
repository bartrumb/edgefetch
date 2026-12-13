package dsl

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func readMicrodataPage(t testing.TB, body string, spec HTMLJSONLdSpec) []any {
	t.Helper()
	spec.Microdata = true
	hs := &HTMLSourceSpec{JSONLd: map[string]HTMLJSONLdSpec{"p": spec}}
	if msg := ValidateHTMLScriptState(hs, "t"); msg != "" {
		t.Fatal(msg)
	}
	res, ok := readHTMLSource(Input{Body: body, URL: "https://example.com/"}, hs, ExecuteOptions{}, nil)
	if !ok {
		t.Fatal("reader refused the page")
	}
	return res.rootObj["p"].([]any)
}

func TestMicrodataReadsItemsAsJSONLdNodes(t *testing.T) {
	product := HTMLJSONLdSpec{Types: []string{"product"}}
	for _, tc := range []struct{ name, body, want string }{
		{"nested items", `<div itemscope itemtype="https://schema.org/Product"><h1 itemprop="name"> A  <b>B</b></h1>
			<div itemprop="brand" itemscope itemtype="http://schema.org/Brand"><span itemprop="name">Acme</span></div>
			<div itemprop="offers" itemscope itemtype="http://schema.org/Offer"><meta itemprop="price" content="9.50"><link itemprop="availability" href="http://schema.org/InStock"></div></div>`,
			`[{"@type":"Product","brand":{"@type":"Brand","name":"Acme"},"name":"A B","offers":{"@type":"Offer","availability":"http://schema.org/InStock","price":"9.50"}}]`},
		{"repeats become a list, doubled text does not", `<div itemscope itemtype="http://schema.org/Product"><meta itemprop="name" content="A"><h1 itemprop="name">A</h1>
			<img itemprop="image" src="/1.png"><img itemprop="image" data-src="/2.png"><a itemprop="url" href="/p">text</a></div>`,
			`[{"@type":"Product","image":["/1.png","/2.png"],"name":"A","url":"/p"}]`},
		{"value attributes", `<div itemscope itemtype="http://schema.org/Product"><data itemprop="sku" value="S1">x</data><time itemprop="releaseDate" datetime="2026-01-02">Jan</time><span itemprop="gtin13 productID">401</span></div>`,
			`[{"@type":"Product","gtin13":"401","productID":"401","releaseDate":"2026-01-02","sku":"S1"}]`},
		{"an item without properties is its text", `<div itemscope itemtype="http://schema.org/Product"><span itemprop="brand" itemscope itemtype="http://schema.org/Brand">Acme</span></div>`,
			`[{"@type":"Product","brand":"Acme"}]`},
		{"a related product inside the product is not returned again", `<div itemscope itemtype="http://schema.org/Product"><b itemprop="name">A</b><div itemprop="isRelatedTo" itemscope itemtype="http://schema.org/Product"><b itemprop="name">B</b></div>
			<div itemscope itemtype="http://schema.org/Product"><b itemprop="name">C</b></div></div><div itemscope itemtype="http://schema.org/Product"><b itemprop="name">D</b></div>`,
			`[{"@type":"Product","isRelatedTo":{"@type":"Product","name":"B"},"name":"A"},{"@type":"Product","name":"D"}]`},
		{"other types, untyped items and reserved names", `<div itemscope itemtype="http://schema.org/Offer"><b itemprop="price">1</b></div><div itemscope><b itemprop="name">x</b></div>
			<div itemscope itemtype="http://schema.org/Product"><b itemprop="@type">Car</b><b itemprop="_type">Car</b></div>`,
			`[{"@type":"Product"}]`},
		{"JSON-LD wins", ldScript(`{"@type":"Product","name":"ld"}`) + `<div itemscope itemtype="http://schema.org/Product"><b itemprop="name">A</b></div>`, `[{"@type":"Product","name":"ld"}]`},
		{"no microdata", `<h1>x</h1>`, `[]`},
	} {
		got, _ := json.Marshal(readMicrodataPage(t, tc.body, product))
		if string(got) != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
	exact := HTMLJSONLdSpec{Types: []string{"Product"}, ExactTypes: true}
	body := `<div itemscope itemtype="http://schema.org/ProductGroup"><b itemprop="name">g</b></div><div itemscope itemtype="http://schema.org/Product"><b itemprop="name">p</b></div>`
	if got, _ := json.Marshal(readMicrodataPage(t, body, exact)); string(got) != `[{"@type":"Product","_type":"Product","name":"p"}]` {
		t.Errorf("exactTypes: %s", got)
	}
	if got := readMicrodataPage(t, body, HTMLJSONLdSpec{Types: []string{"product"}}); len(got) != 2 {
		t.Errorf("types match by substring without exactTypes: %v", got)
	}
}

func TestMicrodataIsBounded(t *testing.T) {
	spec := HTMLJSONLdSpec{Types: []string{"product"}}
	item := `<div itemscope itemtype="http://schema.org/Product"><b itemprop="name">A</b></div>`
	if got := readMicrodataPage(t, strings.Repeat(item, 100), spec); len(got) != MaxMicrodataItems {
		t.Errorf("items: %d", len(got))
	}
	if got := readMicrodataPage(t, strings.Repeat(item, 100), HTMLJSONLdSpec{Types: spec.Types, MaxNodes: 3}); len(got) != 3 {
		t.Errorf("maxNodes: %d", len(got))
	}
	var b strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&b, `<b itemprop="name">n%d</b>`, i)
	}
	wide := readMicrodataPage(t, `<div itemscope itemtype="http://schema.org/Product">`+b.String()+`</div>`, spec)
	if n := len(wide[0].(map[string]any)["name"].([]any)); n != MaxMicrodataValues {
		t.Errorf("values: %d", n)
	}
	deep := strings.Repeat(`<div itemprop="isPartOf" itemscope itemtype="http://schema.org/Product">`, 5000)
	start := time.Now()
	got := readMicrodataPage(t, `<div itemscope itemtype="http://schema.org/Product">`+deep, spec)
	node, depth := got[0].(map[string]any), 1
	for {
		next, ok := node["isPartOf"].(map[string]any)
		if !ok {
			break
		}
		node, depth = next, depth+1
	}
	if depth > MaxMicrodataDepth || time.Since(start) > 2*time.Second {
		t.Errorf("depth %d in %v", depth, time.Since(start))
	}
}

func TestEmitReplaceLinks(t *testing.T) {
	for _, replace := range []bool{false, true} {
		doc, ok := Execute(Spec{
			Source: SourceSpec{Kind: "html"},
			Vars:   map[string]VarSpec{"t": {CSSText: []string{"h1"}}, "file": {Literal: "https://example.com/a.pdf"}},
			Emit:   EmitSpec{TitleTemplate: "{t}", LinksVars: []string{"file"}, ReplaceLinks: replace},
		}, Input{Body: `<h1>Report</h1><a href="/about">About</a>`, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok || doc.ReplaceLinks != replace || len(doc.Links) != 1 || doc.Links[0] != "https://example.com/a.pdf" {
			t.Errorf("replaceLinks %v: %+v", replace, doc)
		}
	}
}
