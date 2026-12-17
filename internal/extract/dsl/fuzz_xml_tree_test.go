package dsl

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzDSLXMLTree drives `source.xml.mode: tree` with arbitrary bodies and arbitrary tree specs. Every spec the
// validator accepts runs over every body. Invariants: no panic; deterministic tree, Markdown and records; valid
// UTF-8 output; select lists within their caps; the tree never nests deeper than maxDepth elements.
func FuzzDSLXMLTree(f *testing.F) {
	seeds := []struct{ body, tree string }{
		{`<rss version="2.0"><channel><title>T</title><item><title>a</title></item><item><title>b</title></item></channel></rss>`, `{"alwaysArray":["item"]}`},
		{`<!DOCTYPE r [<!ENTITY a "x"><!ENTITY b "&a;&a;">]><r><x>&b;&lt;</x></r>`, `{}`},
		{`<dblp><article key="k"><author>A</author><author>B</author><title>T <i>i</i></title></article></dblp>`, `{"mixedText":{"title":""},"select":{"recs":{"tags":["article"],"maxItems":1}}}`},
		{`<a xmlns:dc="urn:dc"><dc:x dc:y="1">v</dc:x><b><c><d/></c></b></a>`, `{"namespaces":{"dc":"urn:dc"},"maxDepth":2,"foldCase":true}`},
		{`<r><i>1</i><i>2</i><i>3</i></r><r2/>`, `{"maxNodes":2,"maxAttrs":1}`},
		{"<r>\x00<a>\xff</a></r>", `{}`},
		{`<nlmSearchResult><document url="https://e/"><content name="title">A <b>b</b></content><content name=" Org ">O</content><content name="x.y">z</content></document></nlmSearchResult>`, `{"foldCase":true,"keyAttr":{"content":"name"},"mixedText":{"content":""},"alwaysArray":["document"]}`},
		{`<?xml version="1.0"?><!DOCTYPE r SYSTEM "http://e/x.dtd"><r>&x;</r>`, `{}`},
	}
	for _, s := range seeds {
		f.Add(s.body, s.tree)
	}
	f.Fuzz(func(t *testing.T, body, treeJSON string) {
		if len(body) > 1<<16 || len(treeJSON) > 4096 {
			return
		}
		var tree XMLTreeSpec
		if err := json.Unmarshal([]byte(treeJSON), &tree); err != nil {
			return
		}
		xs := &XMLFeedSpec{Mode: "tree", Tree: &tree}
		if ValidateXMLTree(xs) != "" {
			return
		}
		root, ok := readXMLTree(body, &tree)
		root2, ok2 := readXMLTree(body, &tree)
		if ok != ok2 {
			t.Fatal("non-deterministic ok")
		}
		if ok && strings.HasPrefix(body, "<!") && !strings.HasPrefix(body, "<!--") && !strings.HasPrefix(body, "<![CDATA[") {
			t.Fatal("a leading DOCTYPE / declaration must reject the document")
		}
		if ok {
			a, _ := json.Marshal(root)
			b, _ := json.Marshal(root2)
			if string(a) != string(b) {
				t.Fatal("non-deterministic tree")
			}
			maxDepth := tree.MaxDepth
			if maxDepth <= 0 {
				maxDepth = DefaultXMLTreeDepth
			}
			for name, sel := range tree.Select {
				limit := sel.MaxItems
				if limit <= 0 {
					limit = DefaultXMLTreeSelectItems
				}
				if items, _ := root[name].([]any); len(items) > limit {
					t.Fatalf("select %s: %d items, cap %d", name, len(items), limit)
				}
			}
			if d := xmlTreeValueDepth(root); d > 2*maxDepth+2 {
				t.Fatalf("tree depth %d exceeds the element bound %d", d, maxDepth)
			}
		}
		spec := Spec{
			Source: SourceSpec{Kind: "xml", XML: xs},
			Vars:   map[string]VarSpec{"n": {Paths: []string{"*"}}},
			Emit: EmitSpec{
				TitleTemplate: "T {n}",
				Sections: []SectionSpec{{
					Heading: "Rows", ArrayPath: "recs", Limit: 25,
					ItemVars: map[string]VarSpec{"t": {Paths: []string{"#tag"}}},
					Columns:  []TableColumnSpec{{Header: "Tag", Template: "{t}"}},
				}},
			},
		}
		in := Input{Body: body, URL: "https://example.com/"}
		doc, okDoc := Execute(spec, in, ExecuteOptions{})
		again, okAgain := Execute(spec, in, ExecuteOptions{})
		if okDoc != okAgain || (okDoc && (doc.Markdown != again.Markdown || len(doc.Records) != len(again.Records))) {
			t.Fatal("non-deterministic output")
		}
		if okDoc && doc != nil && !utf8.ValidString(doc.Markdown) {
			t.Fatal("invalid UTF-8 Markdown")
		}
	})
}

// xmlTreeValueDepth is the nesting depth of a converted value (each element adds an object level and, when
// repeated, an array level).
func xmlTreeValueDepth(v any) int {
	switch t := v.(type) {
	case map[string]any:
		d := 0
		for _, x := range t {
			if c := xmlTreeValueDepth(x); c > d {
				d = c
			}
		}
		return d + 1
	case []any:
		d := 0
		for _, x := range t {
			if c := xmlTreeValueDepth(x); c > d {
				d = c
			}
		}
		return d + 1
	}
	return 0
}
