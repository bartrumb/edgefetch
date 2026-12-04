package dsl

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzDSLEach drives P4 `each` with arbitrary JSON documents and element templates.
// Invariants: no panic, deterministic output, the scalar output cap holds, no invisible
// smuggling characters survive, and the end-to-end Execute path stays sanitized.
func FuzzDSLEach(f *testing.F) {
	seeds := []struct {
		body, tmpl, join string
		limit            int
		nested, dedupe   bool
	}{
		{`{"a":[{"name":"x","id":1},{"name":"y"}]}`, "{name} ({id})", "; ", 0, false, false},
		{`{"a":["p","P","q",null,3,true]}`, "{_value}", ", ", 2, false, true},
		{`{"a":{"name":"solo"}}`, "{name}", "", 0, false, false},
		{`{"a":"lone"}`, "<{_value}>", "|", 0, false, false},
		{`{"a":[{"b":[{"name":"i1"},{"name":"i2"}]},{"b":[]}]}`, "{name}", " / ", 5, true, true},
		{`{"a":[{"name":"202ex200b"},{"name":"[l](javascript:alert(1))"}]}`, "{name}", "`", 0, false, false},
		{`{"a":[[1,2],[3]]}`, "{_value}", ",", 0, false, false},
		{`{"a":[{"name":"` + strings.Repeat("z", 3000) + `"}]}`, "{name}{name}{name}", "", 0, false, false},
	}
	for _, s := range seeds {
		f.Add(s.body, s.tmpl, s.join, s.limit, s.nested, s.dedupe)
	}
	f.Fuzz(func(t *testing.T, body, tmpl, join string, limit int, nested, dedupe bool) {
		if len(body) > 1<<16 || len(tmpl) > 512 || len(join) > 64 {
			return
		}
		dec := json.NewDecoder(strings.NewReader(body))
		dec.UseNumber()
		var root map[string]any
		if dec.Decode(&root) != nil {
			return
		}
		if limit < 0 {
			limit = -limit
		}
		limit %= 600
		elem := &VarSpec{Template: tmpl}
		spec := VarSpec{Paths: []string{"a"}, Join: join, Limit: limit, Each: elem}
		if nested {
			spec.Each = &VarSpec{Paths: []string{"b"}, Join: join, Each: elem}
		}
		if dedupe {
			spec.Dedupe = &EachDedupe{IgnoreCase: limit%2 == 0}
		}
		if reason := ValidateEachSpec(spec, 0); reason != "" {
			t.Fatalf("generated spec invalid: %s", reason)
		}
		lookup := func(string) string { return "" }
		got1, _, _ := evalStage2Var("v", spec, root, true, nil, nil, lookup, nil, nil, "", ExecuteOptions{})
		got2, _, _ := evalStage2Var("v", spec, root, true, nil, nil, lookup, nil, nil, "", ExecuteOptions{})
		if got1 != got2 {
			t.Fatalf("non-deterministic: %q vs %q", got1, got2)
		}
		if len(got1) > MaxScalarOutputBytes {
			t.Fatalf("output %d bytes exceeds scalar cap", len(got1))
		}
		if strings.ContainsAny(got1, string([]rune{0x202e, 0x200b})) {
			t.Fatalf("invisible smuggling char survived: %q", got1)
		}

		full := Spec{
			DSL:    2,
			Source: SourceSpec{Kind: "json"},
			Vars:   map[string]VarSpec{"v": spec},
			Emit:   EmitSpec{TitleTemplate: "T", Bullets: []BulletSpec{{Label: "V", Template: "{v}"}}},
		}
		doc, ok := Execute(full, Input{Body: body, URL: "https://example.test/x"}, ExecuteOptions{})
		if !ok || doc == nil {
			return
		}
		if !utf8.ValidString(doc.Markdown) {
			t.Fatalf("invalid UTF-8 markdown")
		}
		low := strings.ToLower(doc.Markdown)
		if strings.Contains(low, "](javascript:") || strings.Contains(low, "<script") {
			t.Fatalf("unsafe markdown survived: %q", doc.Markdown)
		}
	})
}
