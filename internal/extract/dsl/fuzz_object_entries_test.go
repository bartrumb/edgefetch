package dsl

import (
	"bytes"
	"encoding/json"
	"testing"
	"unicode/utf8"
)

// FuzzDSLObjectEntriesValueField drives PRIMITIVES-RFC P24 `objectEntries.valueField` over arbitrary JSON bodies.
// Invariants: no panic; deterministic output; valid UTF-8 Markdown; at most MaxCollectionItems rows.
func FuzzDSLObjectEntriesValueField(f *testing.F) {
	for _, s := range []string{
		`{"m":{"b":"two","a":"one","n":3,"t":true,"o":{"x":1},"z":null,"l":[1]}}`,
		`{"m":{"[x](javascript:alert(1))":"<b>v</b>","k\n":"line\nbreak"}}`,
		`{"m":{}}`,
		`{"m":"scalar"}`,
		`[1,2]`,
	} {
		f.Add(s, "value")
	}
	f.Add(`{"m":{"a":"1"}}`, "key")
	f.Fuzz(func(t *testing.T, body, valueField string) {
		if len(body) > 1<<16 {
			return
		}
		oe := &ObjectEntriesSpec{Paths: []string{"m"}, ValueField: valueField}
		if ValidateObjectEntries(oe) != "" {
			return
		}
		sec := SectionSpec{ObjectEntries: oe, Limit: 20, ItemTemplate: "**{key}**: {" + valueField + "}"}
		spec := Spec{Source: SourceSpec{Kind: "json"}, Emit: EmitSpec{TitleTemplate: "T", Sections: []SectionSpec{sec}}}
		in := Input{Body: body, URL: "https://example.com/"}
		doc, ok := Execute(spec, in, ExecuteOptions{})
		again, okAgain := Execute(spec, in, ExecuteOptions{})
		if ok != okAgain || (ok && doc.Markdown != again.Markdown) {
			t.Fatal("non-deterministic output")
		}
		if !ok || doc == nil {
			return
		}
		if !utf8.ValidString(doc.Markdown) {
			t.Fatal("invalid UTF-8 Markdown")
		}
		rows, _ := extractObjectEntries(map[string]any{"m": decodeFuzzMap(body)}, oe)
		if len(rows) > MaxCollectionItems {
			t.Fatalf("%d rows over MaxCollectionItems", len(rows))
		}
	})
}

// decodeFuzzMap returns the "m" member of a JSON object body (nil when absent or not JSON).
func decodeFuzzMap(body string) any {
	dec := json.NewDecoder(bytes.NewReader([]byte(body)))
	dec.UseNumber()
	var root map[string]any
	if dec.Decode(&root) != nil {
		return nil
	}
	return root["m"]
}
