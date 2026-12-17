package dsl

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzDSLAutoColumns drives PRIMITIVES-RFC P7 `autoColumns` with arbitrary JSON bodies and specs. Every spec the
// validator accepts runs over every body. Invariants: no panic; deterministic Markdown and records (key order
// never depends on map iteration); a table never wider than `maxCols` (<= MaxAutoColumns); records never wider
// than their cap; valid UTF-8 output.
func FuzzDSLAutoColumns(f *testing.F) {
	seeds := []struct{ body, ac string }{
		{`{"meta":{"labels":{"a":"Ay","b":"Bee"}},"data":[{"b":2,"a":"x","c":null}]}`, `{"from":"labels","labelsPath":"meta.labels","pinFirst":["b"],"fallback":{"from":"firstRowKeys"},"maxCols":6,"records":{"keys":"columns"}}`},
		{`{"data":[{":@id":1,"x":"<b>a|b</b>"},{"y":"[l](https://e.example/)"},{},7]}`, `{"from":"unionKeysFirstN","firstN":3,"exclude":{"prefixes":[":@"]},"records":{"keys":"row","maxFields":2,"maxChars":3}}`},
		{`{"data":[{"k":{"nested":true},"j":[1,2]}]}`, `{"from":"firstRowKeys","emptyValue":"","cellMaxChars":1,"headerMaxChars":1}`},
		{`{"labels":{"a":"\u200bA\n"},"data":[{"a":"é́"}]}`, `{"from":"labels","labelsPath":"labels","exclude":{"keys":["a"]},"fallback":{"from":"unionKeysFirstN"}}`},
		{`{"data":[]}`, `{"from":"firstRowKeys"}`},
		{`{"data":{"a":1}}`, `{"from":"firstRowKeys","maxCols":32}`},
		{`[{"a":1}]`, `{"from":"firstRowKeys"}`},
		// PRIMITIVES-RFC P23 headerRow / headerFallback / skipEmptyRows.
		{`{"data":[{"col0":"Name","col1":"","col2":"<i>Score</i>"},{"col0":"a","col2":"1"},{"col0":"","col1":""},{"col1":"|"}]}`, `{"from":"headerRow","maxCols":2,"headerFallback":"Col {n}","skipEmptyRows":true}`},
		{`{"data":[{"col0":"H"}]}`, `{"from":"headerRow","headerFallback":"{n}{n}","cellMaxChars":1}`},
		{`{"data":[{"x":"no col keys"},{"x":"y"}]}`, `{"from":"headerRow","skipEmptyRows":true}`},
		{`{"data":[{"a":""},{"a":""},{"b":"x"}]}`, `{"from":"firstRowKeys","skipEmptyRows":true,"emptyValue":""}`},
		// DSL v2 batch 18 `order: document`: source key order, duplicates, excluded-only rows, non-object rows.
		{`{"data":[{"z":1,"_id":2,"b":"x","z":3,"a":[1]}]}`, `{"from":"firstRowKeys","order":"document","exclude":{"prefixes":["_"]}}`},
		{`{"data":[7,{"geometry":{},"_k":1},{"b":2}]}`, `{"from":"firstRowKeys","order":"document","exclude":{"prefixes":["_"],"keys":["geometry"]},"fallback":{"from":"firstRowKeys","order":"document"}}`},
		{`{"data":[{"y":1,"x":2}],"data":[{"q":1,"p":2}]}`, `{"from":"labels","labelsPath":"m","fallback":{"from":"firstRowKeys","order":"document"},"maxCols":1}`},
		{`{"data":[{"\u0000":1,"\ud800":2,"a.b":3}]}`, `{"from":"firstRowKeys","order":"document","pinFirst":["a.b"]}`},
		{`{"data":[{"a":null},{},{"a":"x"},5]}`, `{"from":"firstRowKeys","order":"document","records":{"keys":"columns","keepEmpty":true}}`},
		{`{"data":[{"a":null,"b":[]},{"c":{}}]}`, `{"from":"unionKeysFirstN","records":{"keys":"row","maxFields":1,"keepEmpty":true}}`},
	}
	for _, s := range seeds {
		f.Add(s.body, s.ac)
	}
	f.Fuzz(func(t *testing.T, body, acJSON string) {
		if len(body) > 1<<16 || len(acJSON) > 4096 {
			return
		}
		var ac AutoColumnsSpec
		if err := json.Unmarshal([]byte(acJSON), &ac); err != nil {
			return
		}
		sec := SectionSpec{Heading: "Rows", ArrayPath: "data", Limit: 25, AutoColumns: &ac}
		if ValidateSectionAutoColumns(sec) != "" {
			return
		}
		spec := Spec{Source: SourceSpec{Kind: "json"}, Emit: EmitSpec{TitleTemplate: "T", Sections: []SectionSpec{sec}}}
		in := Input{Body: body, URL: "https://example.com/"}
		doc, ok := Execute(spec, in, ExecuteOptions{})
		again, okAgain := Execute(spec, in, ExecuteOptions{})
		if ok != okAgain || (ok && (doc.Markdown != again.Markdown || len(doc.Records) != len(again.Records))) {
			t.Fatal("non-deterministic output")
		}
		if !ok || doc == nil {
			return
		}
		if !utf8.ValidString(doc.Markdown) {
			t.Fatal("invalid UTF-8 Markdown")
		}
		maxCols := ac.MaxCols
		if maxCols <= 0 {
			maxCols = DefaultAutoColumns
		}
		if _, after, found := strings.Cut(doc.Markdown, "## Rows\n\n"); found {
			header, _, _ := strings.Cut(after, "\n")
			if cols := strings.Count(header, " | ") + 1; cols > maxCols {
				t.Fatalf("%d columns, cap %d: %q", cols, maxCols, header)
			}
		}
		// `order: document` never invents a key: every key it returns for a row is one of the row's own keys,
		// at most MaxAutoColumnsRowKeys of them, without repeats.
		if ac.Order == AutoColumnsOrderDocument {
			row := map[string]any{"a": 1, "b": 2}
			got := autoColumnsDocumentKeys(row, strings.Split(body, ""), ac.Exclude)
			seen := map[string]bool{}
			for _, k := range got {
				if _, has := row[k]; !has || seen[k] {
					t.Fatalf("document keys %v not a set of row keys", got)
				}
				seen[k] = true
			}
			if len(got) > MaxAutoColumnsRowKeys {
				t.Fatalf("%d document keys, cap %d", len(got), MaxAutoColumnsRowKeys)
			}
		}
		recCap := maxCols
		if ac.Records != nil && ac.Records.Keys == "row" {
			recCap = MaxAutoColumnsRecordFields
		}
		for i, rec := range doc.Records {
			if len(rec) > recCap {
				t.Fatalf("record has %d fields, cap %d", len(rec), recCap)
			}
			if !jsonEqual(rec, again.Records[i]) {
				t.Fatalf("record %d differs between runs", i)
			}
		}
	})
}

func jsonEqual(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb)
}
