package dsl

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func xmlTreeJSON(t *testing.T, body string, spec *XMLTreeSpec) string {
	t.Helper()
	root, ok := readXMLTree(body, spec)
	if !ok {
		return "<nil>"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(root); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func TestXMLTreeMapping(t *testing.T) {
	cases := []struct {
		name, body string
		spec       *XMLTreeSpec
		want       string
	}{
		{
			name: "leaf, attrs, text and repeats",
			body: `<?xml version="1.0"?><rss version="2.0"><channel><title>Feed &amp; Co</title>` +
				`<item><title>A</title><link>https://a/</link></item><item><title>B</title><guid isPermaLink="false">g</guid></item>` +
				`</channel></rss>`,
			want: `{"rss":{"@version":"2.0","channel":{"item":[{"link":"https://a/","title":"A"},{"guid":{"#text":"g","@isPermaLink":"false"},"title":"B"}],"title":"Feed & Co"}}}`,
		},
		{
			name: "single child stays single unless alwaysArray",
			body: `<r><item><t>x</t></item><e/></r>`,
			spec: &XMLTreeSpec{AlwaysArray: []string{"item"}},
			want: `{"r":{"e":"","item":[{"t":"x"}]}}`,
		},
		{
			name: "namespaces: bound prefix kept, unbound local, xmlns dropped",
			body: `<feed xmlns="http://www.w3.org/2005/Atom" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:x="urn:x">` +
				`<link href="h"/><dc:creator>Ann</dc:creator><x:y x:z="1">v</x:y></feed>`,
			spec: &XMLTreeSpec{Namespaces: map[string]string{"dc": "http://purl.org/dc/elements/1.1/"}},
			want: `{"feed":{"dc:creator":"Ann","link":{"@href":"h"},"y":{"#text":"v","@z":"1"}}}`,
		},
		{
			name: "foldCase lowers element and attribute keys",
			body: `<Document><SetId Root="R1"/><Title>T</Title></Document>`,
			spec: &XMLTreeSpec{FoldCase: true},
			want: `{"document":{"setid":{"@root":"R1"},"title":"T"}}`,
		},
		{
			name: "mixedText flattens descendants with the separator",
			body: `<doc><text id="s1"><p>One <b>two</b></p><p>three</p></text><title>A <i>B</i> C</title></doc>`,
			spec: &XMLTreeSpec{MixedText: map[string]string{"text": " ", "title": ""}},
			want: `{"doc":{"text":{"#text":"One  two three","@id":"s1"},"title":"A B C"}}`,
		},
		{
			name: "select collects outermost matches in document order with #tag",
			body: `<dblp><article key="a1"><title>T1</title></article><www><inproceedings key="nested"/></www>` +
				`<inproceedings key="i1"><title>T2</title><article key="inner"/></inproceedings></dblp>`,
			spec: &XMLTreeSpec{Select: map[string]XMLTreeSelectSpec{"recs": {Tags: []string{"article", "inproceedings"}}}},
			want: `{"dblp":{"article":{"@key":"a1","title":"T1"},"inproceedings":{"@key":"i1","article":{"@key":"inner"},"title":"T2"},"www":{"inproceedings":{"@key":"nested"}}},` +
				`"recs":[{"#tag":"article","@key":"a1","title":"T1"},{"#tag":"inproceedings","@key":"nested"},{"#tag":"inproceedings","@key":"i1","article":{"@key":"inner"},"title":"T2"}]}`,
		},
		{
			name: "select of a string leaf and maxItems",
			body: `<urlset><url><loc>a</loc></url><url><loc>b</loc></url><url><loc>c</loc></url></urlset>`,
			spec: &XMLTreeSpec{Select: map[string]XMLTreeSelectSpec{"locs": {Tags: []string{"loc"}, MaxItems: 2}}},
			want: `{"locs":[{"#tag":"loc","#text":"a"},{"#tag":"loc","#text":"b"}],"urlset":{"url":[{"loc":"a"},{"loc":"b"},{"loc":"c"}]}}`,
		},
		{
			name: "CDATA and comments",
			body: `<r><d><![CDATA[<b>x</b> & y]]><!-- c --></d></r>`,
			want: `{"r":{"d":"<b>x</b> & y"}}`,
		},
		{
			name: "whitespace-only text between children is dropped",
			body: "<r>\n  <a>1</a>\n  <b>2</b>\n</r>",
			want: `{"r":{"a":"1","b":"2"}}`,
		},
		{
			name: "keyAttr keys elements by an attribute value (folded), drops it, and keeps invalid values as-is",
			body: `<nlmSearchResult><document url="u1"><content name="title">T <span>x</span></content>` +
				`<content name="FullSummary" lang="en">S</content><content name="altTitle">A1</content><content name="altTitle">A2</content>` +
				`<content name="a.b">dot</content><content>none</content></document></nlmSearchResult>`,
			spec: &XMLTreeSpec{FoldCase: true, KeyAttr: map[string]string{"content": "name"}, MixedText: map[string]string{"content": ""}, AlwaysArray: []string{"title"}},
			want: `{"nlmsearchresult":{"document":{"@url":"u1","alttitle":["A1","A2"],"content":[{"#text":"dot","@name":"a.b"},"none"],"fullsummary":{"#text":"S","@lang":"en"},"title":["T x"]}}}`,
		},
		{
			name: "keyAttr select matches the element name and reports the resulting key",
			body: `<response><doc><str name="id">1</str><arr name="tags"><str>a</str><str>b</str></arr></doc></response>`,
			spec: &XMLTreeSpec{KeyAttr: map[string]string{"str": "name", "arr": "name"}, Select: map[string]XMLTreeSelectSpec{"strs": {Tags: []string{"str"}}}},
			want: `{"response":{"doc":{"id":"1","tags":{"str":["a","b"]}}},"strs":[{"#tag":"id","#text":"1"},{"#tag":"str","#text":"a"},{"#tag":"str","#text":"b"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := xmlTreeJSON(t, tc.body, tc.spec); got != tc.want {
				t.Fatalf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestXMLTreeSafety(t *testing.T) {
	t.Run("doctype rejects the document", func(t *testing.T) {
		for _, body := range []string{
			`<?xml version="1.0"?><!DOCTYPE r [<!ENTITY xxe SYSTEM "file:///etc/passwd"><!ENTITY a "aaaaaaaa"><!ENTITY b "&a;&a;&a;&a;">]><r><x>&xxe;</x><y>&b;</y></r>`,
			`<!DOCTYPE html><r><x>1</x></r>`,
			`<r><x>1</x><!DOCTYPE r></r>`,
			`<r><!ENTITY a "x"><x>1</x></r>`,
		} {
			if got := xmlTreeJSON(t, body, nil); got != "<nil>" {
				t.Fatalf("%q: want rejection, got %s", body, got)
			}
		}
	})
	t.Run("undeclared entities stay literal; predefined and character references decode", func(t *testing.T) {
		body := `<r><x>&xxe;</x><y>&b;</y><z>&lt;&#65;&#x42;&amp;&quot;&apos;&gt;</z><w><![CDATA[&lt;]]></w></r>`
		got := xmlTreeJSON(t, body, nil)
		want := `{"r":{"w":"&lt;","x":"&xxe;","y":"&b;","z":"<AB&\"'>"}}`
		if got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	})
	t.Run("maxBytes rejects larger bodies", func(t *testing.T) {
		if got := xmlTreeJSON(t, `<r>`+strings.Repeat("x", 100)+`</r>`, &XMLTreeSpec{MaxBytes: 50}); got != "<nil>" {
			t.Fatalf("want rejection, got %s", got)
		}
	})
	t.Run("maxDepth skips deeper subtrees", func(t *testing.T) {
		got := xmlTreeJSON(t, `<a><b><c><d>deep</d></c><k>v</k></b></a>`, &XMLTreeSpec{MaxDepth: 3})
		if want := `{"a":{"b":{"c":"","k":"v"}}}`; got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	})
	t.Run("maxNodes stops the parse and keeps what was read", func(t *testing.T) {
		got := xmlTreeJSON(t, `<r><i>1</i><i>2</i><i>3</i><i>4</i></r>`, &XMLTreeSpec{MaxNodes: 3})
		if want := `{"r":{"i":["1","2"]}}`; got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	})
	t.Run("maxAttrs drops extra attributes and long names are skipped", func(t *testing.T) {
		long := strings.Repeat("n", MaxXMLTreeNameLen+1)
		got := xmlTreeJSON(t, `<r a="1" b="2" c="3"><`+long+`>x</`+long+`><k>v</k></r>`, &XMLTreeSpec{MaxAttrs: 2})
		if want := `{"r":{"@a":"1","@b":"2","k":"v"}}`; got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	})
	t.Run("syntax error keeps the parsed prefix", func(t *testing.T) {
		got := xmlTreeJSON(t, `<r><a>1</a><b>2</b><c x=">`, nil)
		if want := `{"r":{"a":"1","b":"2"}}`; got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	})
	t.Run("no document element", func(t *testing.T) {
		for _, body := range []string{"", "   ", "plain text", `<?xml version="1.0"?><!-- only -->`} {
			if got := xmlTreeJSON(t, body, nil); got != "<nil>" {
				t.Fatalf("%q: want nil, got %s", body, got)
			}
		}
	})
	t.Run("non-UTF-8 declaration stops the parse", func(t *testing.T) {
		if got := xmlTreeJSON(t, `<?xml version="1.0" encoding="ISO-8859-1"?><r>x</r>`, nil); got != "<nil>" {
			t.Fatalf("want nil, got %s", got)
		}
	})
}

func TestXMLTreeExecutePipeline(t *testing.T) {
	spec := Spec{
		Source: SourceSpec{Kind: "xml", XML: &XMLFeedSpec{Mode: "tree", RequireAnyTags: []string{"rss"}, Tree: &XMLTreeSpec{AlwaysArray: []string{"item"}}}},
		Vars: map[string]VarSpec{
			"title": {Paths: []string{"rss.channel.title"}},
			"n":     {Paths: []string{"rss.channel.item"}, Format: "array_len"},
		},
		Emit: EmitSpec{
			TitleTemplate: "{title} ({n})",
			Sections: []SectionSpec{{
				Heading:   "Items",
				ArrayPath: "rss.channel.item",
				ItemVars:  map[string]VarSpec{"t": {Paths: []string{"title"}}, "g": {Paths: []string{"guid.#text", "guid"}}},
				Columns:   []TableColumnSpec{{Header: "Title", Template: "{t}"}, {Header: "GUID", Template: "{g}"}},
			}},
		},
	}
	body := `<rss><channel><title>News</title><item><title>One</title><guid isPermaLink="false">x1</guid></item></channel></rss>`
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/feed"}, ExecuteOptions{})
	if !ok {
		t.Fatal("expected a document")
	}
	if doc.Title != "News (1)" {
		t.Fatalf("title %q", doc.Title)
	}
	if !strings.Contains(doc.Markdown, "| One | x1 |") {
		t.Fatalf("markdown:\n%s", doc.Markdown)
	}
	if _, ok := Execute(spec, Input{Body: `<feed><title>x</title></feed>`, URL: "https://example.com/"}, ExecuteOptions{}); ok {
		t.Fatal("requireAnyTags must reject a body without <rss")
	}
}
