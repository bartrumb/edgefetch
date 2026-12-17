package dsl

import (
	"encoding/json"
	"testing"
	"unicode/utf8"
)

// FuzzDSLHTMLFragments drives `source.json.htmlFragments` with arbitrary JSON bodies (the `html` field carries
// arbitrary markup) and arbitrary fragment lists. Every list the validator accepts runs over every body.
// Invariants: no panic; deterministic Markdown and records; valid UTF-8 output; at most MaxSelectAllItems rows per
// output; the caller's root object is never written.
func FuzzDSLHTMLFragments(f *testing.F) {
	seeds := []struct{ body, frags string }{
		{`{"html":"<div class='r' data-id='1'><b class='t'>A &amp; B</b></div><div class='r'>x</div>"}`, `[{"path":"html","selectAll":{"rows":{"css":".r","fields":{"id":{"cssAttr":{"selector":":scope","attr":"data-id"}},"t":{"cssText":[".t"]}}}}}]`},
		{`{"d":{"body":"<table><tr><th>K</th><td>V</td></tr></table><dl><dt>a</dt><dd>b</dd></dl>"}}`, `[{"path":"d.body","tables":{"kv":{"mode":"kv"}},"dlKv":{"facts":{}}}]`},
		{`{"html":"<p>unterminated <b><i>","x":"<li>1</li><li>2</li>"}`, `[{"path":"html","maxBytes":8,"selectAll":{"p":{"css":"p","fields":{"t":{"cssText":[":scope"]}}}}},{"path":"x","selectAll":{"li":{"css":"li","maxItems":1,"fields":{"t":{"cssText":[":scope"]}}}}}]`},
		{`{"html":"\u0000<scr\u0000ipt>alert(1)</script><p>&#0;ok</p>"}`, `[{"path":"html","selectAll":{"p":{"css":"p","fields":{"t":{"cssAllText":{"selector":"p","join":" "}}}}}}]`},
		{`{"html":42}`, `[{"path":"html","dlKv":{"d":{}}}]`},
		{`[{"html":"<p>a</p>"}]`, `[{"path":"html","selectAll":{"p":{"css":"p","fields":{"t":{"cssText":[":scope"]}}}}}]`},
	}
	for _, s := range seeds {
		f.Add(s.body, s.frags)
	}
	f.Fuzz(func(t *testing.T, body, fragsJSON string) {
		if len(body) > 1<<16 || len(fragsJSON) > 4096 {
			return
		}
		var frags []HTMLFragmentSpec
		if err := json.Unmarshal([]byte(fragsJSON), &frags); err != nil {
			return
		}
		if ValidateHTMLFragments(frags) != "" {
			return
		}
		var root map[string]any
		if err := json.Unmarshal([]byte(body), &root); err == nil && root != nil {
			before, _ := json.Marshal(root)
			out := applyHTMLFragments(root, frags, Input{URL: "https://example.com/"}, ExecuteOptions{}, map[string][]string{})
			after, _ := json.Marshal(root)
			if string(before) != string(after) {
				t.Fatal("applyHTMLFragments wrote into the caller's root object")
			}
			for _, fr := range frags {
				for name := range fr.SelectAll {
					if rows, isArr := out[name].([]any); isArr && len(rows) > MaxSelectAllItems {
						t.Fatalf("%s: %d rows, cap %d", name, len(rows), MaxSelectAllItems)
					}
				}
			}
		}
		// Every output becomes a section, so the whole pipeline (Stage 2 rows + Stage 3 emitter) runs on it.
		var sections []SectionSpec
		for _, fr := range frags {
			for name := range fr.SelectAll {
				sections = append(sections, SectionSpec{Heading: name, ArrayPath: name, Limit: 25, Columns: []TableColumnSpec{{Header: "Row", Template: "{t}"}}})
			}
		}
		spec := Spec{
			Source: SourceSpec{Kind: "json", JSON: &JSONSourceSpec{HTMLFragments: frags}},
			Emit:   EmitSpec{TitleTemplate: "T", Sections: sections},
		}
		in := Input{Body: body, URL: "https://example.com/"}
		doc, ok := Execute(spec, in, ExecuteOptions{})
		again, okAgain := Execute(spec, in, ExecuteOptions{})
		if ok != okAgain || (ok && (doc.Markdown != again.Markdown || len(doc.Records) != len(again.Records))) {
			t.Fatal("non-deterministic output")
		}
		if ok && doc != nil && !utf8.ValidString(doc.Markdown) {
			t.Fatal("invalid UTF-8 Markdown")
		}
	})
}
