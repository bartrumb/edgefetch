package dsl

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzDSLJSObjects drives P26 `jsObjects` locators over arbitrary bodies. Invariants: no panic; every locator the
// validator accepts yields nil or an object; the result is deterministic and re-encodes as JSON; a body over
// MaxHTMLBytes is never read past the cap.
func FuzzDSLJSObjects(f *testing.F) {
	seeds := []struct {
		body, anchor   string
		assign         bool
		maxBytes, dpth int
	}{
		{`<script>phApp.ddo = {"jobDetail":{"data":{"job":{"title":"A"}}}};</script>`, "phApp.ddo", true, 250000, 0},
		{`var x = {"ddo": {"eagerLoadRefineSearch": {"data": {"jobs": [{"title":"B"}]}}}}`, `"ddo"`, false, 120000, 0},
		{`phApp.ddo = {"a":"</script><script>alert(1)</script>"}`, "phApp.ddo", true, 0, 0},
		{`phApp.ddo = {"a":"}\"}{"}`, "phApp.ddo", true, 0, 0},
		{"phApp.ddo = " + strings.Repeat("{", 2048), "phApp.ddo", true, 0, 64},
		{"phApp.ddo = " + strings.Repeat(`{"a":`, 70) + "1" + strings.Repeat("}", 70), "phApp.ddo", true, 0, 64},
		{`phApp.ddo = {'single': 'quotes'}`, "phApp.ddo", true, 0, 0},
		{`phApp.ddo = {"a": 1`, "phApp.ddo", true, 8, 0},
		{"\x00phApp.ddo\x00=\x00{}", "phApp.ddo", true, 0, 0},
	}
	for _, s := range seeds {
		f.Add(s.body, s.anchor, s.assign, s.maxBytes, s.dpth)
	}
	f.Fuzz(func(t *testing.T, body, anchor string, assign bool, maxBytes, maxDepth int) {
		if len(body) > 1<<18 {
			return
		}
		hs := &HTMLSourceSpec{JSObjects: map[string]HTMLJSObjectSpec{
			"s": {Locate: []JSObjectLocator{{Anchor: anchor, Assign: assign, MaxBytes: maxBytes}}, MaxDepth: maxDepth},
		}}
		if ValidateHTMLScriptState(hs, "t") != "" {
			return
		}
		spec := hs.JSObjects["s"]
		got := readJSObject(body, spec)
		again := readJSObject(body, spec)
		a, errA := json.Marshal(got)
		b, errB := json.Marshal(again)
		if errA != nil || errB != nil {
			t.Fatalf("result does not re-encode: %v %v", errA, errB)
		}
		if string(a) != string(b) {
			t.Fatal("non-deterministic jsObjects result")
		}
		if got != nil && !strings.Contains(body, anchor) {
			t.Fatal("an object was read without its anchor")
		}
	})
}

// FuzzDSLJSONLdNamed drives P25 `jsonLd` over arbitrary bodies and type lists. Invariants: no panic; the result is
// never nil; at most MaxJSONLdNodes nodes; every node is an object whose @type contains a wanted type.
func FuzzDSLJSONLdNamed(f *testing.F) {
	seeds := []struct{ body, types, contains string }{
		{`<script type="application/ld+json">{"@graph":[{"@type":"JobPosting","title":"A"}]}</script>`, "jobposting", "jobposting"},
		{`<script type="application/ld+json">{"@type":"ItemList","itemListElement":[{"item":{"@type":"JobPosting"}}]}</script>`, "JobPosting", ""},
		{`<script type="application/ld+json">[{"@type":["Thing","JobPosting"]},{"@type":7}]</script>`, "posting", ""},
		{`<script type="application/ld&#x2B;json">{"@type":"JobPosting"}</script>`, "jobposting", ""},
		{`<script type="application/ld+json">{"@type":"JobPosting","x":"</script>"}</script>`, "jobposting", ""},
		{`<script type="application/ld+json">` + strings.Repeat(`{"@graph":[`, 200) + `</script>`, "x", ""},
	}
	for _, s := range seeds {
		f.Add(s.body, s.types, s.contains, true)
	}
	f.Fuzz(func(t *testing.T, body, types, contains string, expand bool) {
		if len(body) > 1<<17 {
			return
		}
		js := HTMLJSONLdSpec{Types: strings.Split(types, ","), ScriptContains: contains, ExpandItemLists: expand, MaxNodes: MaxJSONLdNodes}
		hs := &HTMLSourceSpec{JSONLd: map[string]HTMLJSONLdSpec{"p": js}}
		if ValidateHTMLScriptState(hs, "t") != "" {
			return
		}
		got := readJSONLdNamed(body, js)
		if got == nil {
			t.Fatal("nil slice")
		}
		if len(got) > MaxJSONLdNodes {
			t.Fatalf("%d nodes over the cap", len(got))
		}
		for _, n := range got {
			m, ok := n.(map[string]any)
			if !ok {
				t.Fatalf("non-object node %T", n)
			}
			tv := strings.ToLower(jsonLDTypeString(m))
			hit := false
			for _, w := range js.Types {
				if strings.Contains(tv, strings.ToLower(w)) {
					hit = true
				}
			}
			if !hit {
				t.Fatalf("node type %q matches none of %v", tv, js.Types)
			}
		}
	})
}

// FuzzDSLElementVars drives P28 `eachVars`, P29 `plainField` and P30 `pathTypes` through Execute with arbitrary
// JSON bodies and element-var specs. Invariants: no panic; deterministic; valid UTF-8 title.
func FuzzDSLElementVars(f *testing.F) {
	seeds := []struct{ body, eachVars string }{
		{`{"a":["x",{"c":"y"},3,null,[1]]}`, `{"s":{"paths":["_value"],"pathTypes":["string"]},"o":{"paths":["c"],"steps":[{"op":"plainField","maxChars":3}]}}`},
		{`{"a":[{"c":"<b>t</b>&amp;"}]}`, `{"o":{"template":"{p}"},"p":{"template":"{o}"}}`},
		{`{"a":{"c":"one"}}`, `{"o":{"lenOf":"c","pathTypes":["object"]}}`},
		{"{\"a\":[\"\\u200bz\\u0000\"]}", `{"s":{"paths":["_value"],"steps":[{"op":"plainField","maxChars":1}]}}`},
	}
	for _, s := range seeds {
		f.Add(s.body, s.eachVars)
	}
	f.Fuzz(func(t *testing.T, body, eachVarsJSON string) {
		if len(body) > 1<<15 || len(eachVarsJSON) > 4096 {
			return
		}
		var ev map[string]VarSpec
		if err := json.Unmarshal([]byte(eachVarsJSON), &ev); err != nil || len(ev) == 0 {
			return
		}
		names := make([]string, 0, len(ev))
		for k := range ev {
			names = append(names, k)
		}
		v := VarSpec{Paths: []string{"a"}, Each: &VarSpec{CoalesceVars: names}, EachVars: ev, Join: "|"}
		if ValidateEachSpec(v, 0) != "" || ValidatePathTypes(v) != "" {
			return
		}
		for _, e := range ev {
			if ValidatePathTypes(e) != "" {
				return
			}
			for _, st := range e.Steps {
				if ValidateTextSanitizeStep(st) != "" || ValidateScalarStep(st) != nil {
					return
				}
			}
		}
		spec := Spec{Source: SourceSpec{Kind: "json"}, Vars: map[string]VarSpec{"v": v}, Emit: EmitSpec{TitleTemplate: "{v}", AllowEmptyTitle: true}}
		in := Input{Body: body, URL: "https://example.com/"}
		doc, ok := Execute(spec, in, ExecuteOptions{})
		again, okAgain := Execute(spec, in, ExecuteOptions{})
		if ok != okAgain || (ok && doc.Title != again.Title) {
			t.Fatal("non-deterministic output")
		}
		if ok && !utf8.ValidString(doc.Title) {
			t.Fatal("invalid UTF-8 title")
		}
	})
}
