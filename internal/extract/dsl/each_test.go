package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func eachTestObj(t *testing.T, raw string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return m
}

func eachTestSpec(t *testing.T, raw string) VarSpec {
	t.Helper()
	var v VarSpec
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("spec: %v", err)
	}
	return v
}

func TestEachVarTable(t *testing.T) {
	const doc = `{
		"labels": [
			{"name": "Blue Note", "catno": "BST 84195"},
			{"name": "", "catno": "X1"},
			{"name": "blue note", "catno": "BST 84195"},
			{"name": "Liberty", "catno": 7},
			"stray-string",
			{"name": "Capitol"}
		],
		"tags": ["jazz", "", "Jazz", "bop", 3, true, null],
		"creator": "Ada Lovelace",
		"creatorObj": {"name": "Grace Hopper"},
		"pis": [{"full_name": "Ann Lee", "is_contact": true}, {"full_name": "Bo Chen", "is_contact": false}],
		"orgs": [{"name": "Acme", "ids": [{"type": "grid", "v": "g.1"}, {"type": "isni", "v": "0000 1"}]}, {"name": "Beta", "ids": []}],
		"brokers": [{"name": "Jo Ray", "crd": "1234"}, {"name": "Al Fox", "crd": ""}],
		"suffix": "!"
	}`
	obj := eachTestObj(t, doc)
	outer := func(name string) string {
		if name == "suffix" {
			return "!"
		}
		if name == "region" {
			return "EU"
		}
		return ""
	}

	cases := []struct {
		name string
		spec string
		want string
	}{
		{"template with whenVars drops empties and non-objects without the key",
			`{"paths":["labels"],"each":{"template":"{name} ({catno})","whenVars":["name"]},"join":"; "}`,
			"Blue Note (BST 84195); blue note (BST 84195); Liberty (7); Capitol ()"},
		{"dedupe ignoreCase keeps the first spelling",
			`{"paths":["labels"],"each":{"template":"{name} ({catno})","whenVars":["name"]},"join":"; ","dedupe":{"ignoreCase":true}}`,
			"Blue Note (BST 84195); Liberty (7); Capitol ()"},
		{"limit counts kept items after dedupe",
			`{"paths":["labels"],"each":{"paths":["name"]},"join":", ","limit":2,"dedupe":{"ignoreCase":true}}`,
			"Blue Note, Liberty"},
		{"exact-case dedupe",
			`{"paths":["tags"],"each":{"paths":["_value"]},"join":"|","dedupe":{}}`,
			"jazz|Jazz|bop|3|true"},
		{"scalar elements are exposed as _value",
			`{"paths":["tags"],"each":{"template":"#{_value}","whenVars":["_value"]},"join":" "}`,
			"#jazz #Jazz #bop #3 #true"},
		{"lone string is one element",
			`{"paths":["creator"],"each":{"paths":["_value"],"upper":true},"join":", "}`,
			"ADA LOVELACE"},
		{"lone object is one element",
			`{"paths":["creatorObj"],"each":{"paths":["name"]},"join":", "}`,
			"Grace Hopper"},
		{"first path that yields a result wins",
			`{"paths":["missing","creatorObj","creator"],"each":{"paths":["name"]}}`,
			"Grace Hopper"},
		{"outer vars are readable, element keys shadow them",
			`{"paths":["brokers"],"each":{"template":"{name}{suffix} [{region}]"},"join":"; "}`,
			"Jo Ray! [EU]; Al Fox! [EU]"},
		{"element coalesce and fallbackTemplate",
			`{"paths":["brokers"],"each":{"template":"{name} (CRD {crd})","whenVars":["crd"],"fallbackTemplate":"{name}"},"join":"; "}`,
			"Jo Ray (CRD 1234); Al Fox"},
		{"steps run per element",
			`{"paths":["pis"],"each":{"paths":["full_name"],"steps":[{"op":"case","case":"upper"}]},"join":", "}`,
			"ANN LEE, BO CHEN"},
		{"itemWrap applies to each kept result",
			`{"paths":["pis"],"each":{"paths":["full_name"]},"itemWrap":"*","join":", "}`,
			"*Ann Lee*, *Bo Chen*"},
		{"no join returns the first result",
			`{"paths":["pis"],"each":{"paths":["full_name"]}}`,
			"Ann Lee"},
		{"defaultArrayJoin is the join fallback",
			`{"paths":["pis"],"each":{"paths":["full_name"]},"defaultArrayJoin":" / "}`,
			"Ann Lee / Bo Chen"},
		{"fallbackTemplate when whenVars is unmet",
			`{"paths":["orgs"],"each":{"template":"{name}: {idlist}","whenVars":["idlist"],"fallbackTemplate":"{name}"},"join":"; "}`,
			"Acme; Beta"},
		{"empty result falls back to default",
			`{"paths":["pis"],"each":{"paths":["nope"]},"default":"n/a"}`,
			"n/a"},
		{"missing path yields empty",
			`{"paths":["nope"],"each":{"paths":["name"]},"join":", "}`,
			""},
		{"sliceMax applies per element",
			`{"paths":["pis"],"each":{"paths":["full_name"],"sliceMax":3},"join":","}`,
			"Ann,Bo "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := eachTestSpec(t, tc.spec)
			if reason := ValidateEachSpec(spec, 0); reason != "" {
				t.Fatalf("spec should validate: %s", reason)
			}
			got, _, _ := evalStage2Var("out", spec, obj, true, nil, nil, outer, nil, nil, "", ExecuteOptions{})
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// The nested element var sees its own element's fields; an inner `each` runs over a field of
// the outer element.
func TestEachNestedElementScope(t *testing.T) {
	obj := eachTestObj(t, `{"orgs":[{"name":"Acme","ids":[{"type":"grid","v":"g.1"},{"type":"isni","v":"0000 1"}]},{"name":"Beta","ids":[]}]}`)
	outerSpec := eachTestSpec(t, `{"paths":["orgs"],"join":"; ","each":{"paths":["ids"],"each":{"template":"{type}: {v}"},"join":", "}}`)
	if reason := ValidateEachSpec(outerSpec, 0); reason != "" {
		t.Fatalf("validate: %s", reason)
	}
	got, _, _ := evalStage2Var("out", outerSpec, obj, true, nil, nil, func(string) string { return "" }, nil, nil, "", ExecuteOptions{})
	if want := "grid: g.1, isni: 0000 1"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestEachBudgetCapsEvaluations(t *testing.T) {
	outerArr := make([]any, 0, 100)
	for i := 0; i < 100; i++ {
		innerArr := make([]any, 0, 100)
		for j := 0; j < 100; j++ {
			innerArr = append(innerArr, "x")
		}
		outerArr = append(outerArr, map[string]any{"in": innerArr})
	}
	obj := map[string]any{"rows": outerArr}
	spec := VarSpec{
		Paths: []string{"rows"},
		Join:  "|",
		Each: &VarSpec{
			Paths: []string{"in"},
			Join:  ",",
			Each:  &VarSpec{Template: "{_value}"},
		},
	}
	got, _, _ := evalStage2Var("out", spec, obj, true, nil, nil, nil, nil, nil, "", ExecuteOptions{})
	// Every outer element costs 1 evaluation plus 1 per inner element (101 each); the
	// 4,000 budget is exhausted part-way through the 40th outer element.
	rows := strings.Split(got, "|")
	if len(rows) != 40 {
		t.Fatalf("rows = %d, want 40", len(rows))
	}
	if n := strings.Count(rows[0], "x"); n != 100 {
		t.Fatalf("first row has %d items, want 100", n)
	}
	if n := strings.Count(rows[39], "x"); n != 4000-39*101-1 {
		t.Fatalf("last row has %d items, want %d", n, 4000-39*101-1)
	}
}

func TestEachDepthCapAtRuntime(t *testing.T) {
	// A third level is rejected at compile time; at runtime it simply yields nothing.
	obj := map[string]any{"a": []any{map[string]any{"b": []any{map[string]any{"c": []any{"deep"}}}}}}
	spec := VarSpec{Paths: []string{"a"}, Each: &VarSpec{Paths: []string{"b"}, Each: &VarSpec{Paths: []string{"c"}, Each: &VarSpec{Template: "{_value}"}}}}
	if reason := ValidateEachSpec(spec, 0); !strings.Contains(reason, "MaxEachDepth") {
		t.Fatalf("validate = %q, want depth error", reason)
	}
	got, _, _ := evalStage2Var("out", spec, obj, true, nil, nil, nil, nil, nil, "", ExecuteOptions{})
	if got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestValidateEachSpec(t *testing.T) {
	cases := []struct {
		spec string
		want string
	}{
		{`{"paths":["a"],"each":{"paths":["b"]}}`, ""},
		{`{"jsonLdPaths":["creator"],"each":{"paths":["name"]}}`, ""},
		{`{"paths":["a"],"dedupe":{}}`, "dedupe requires each"},
		{`{"template":"{x}","each":{"paths":["b"]}}`, "each requires paths"},
		{`{"paths":["a"],"subField":"x","each":{"paths":["b"]}}`, "subField"},
		{`{"paths":["a"],"subFieldsJoin":{"fields":["x"],"sep":" "},"each":{"paths":["b"]}}`, "subFieldsJoin"},
		{`{"paths":["a"],"domObjectScalar":true,"each":{"paths":["b"]}}`, "domObjectScalar"},
		{`{"paths":["a"],"preferWhere":{"path":"x","equals":"y"},"each":{"paths":["b"]}}`, "preferWhere"},
		{`{"paths":["a"],"format":"array_len","each":{"paths":["b"]}}`, "format:array_len"},
		{`{"paths":["a"],"format":"trim","each":{"paths":["b"]}}`, ""},
		{`{"paths":["a"],"steps":[{"op":"count"}],"each":{"paths":["b"]}}`, "steps[0].op:count"},
		{`{"paths":["a"],"steps":[{"op":"trim"}],"each":{"paths":["b"]}}`, ""},
		{`{"paths":["a"],"each":{"cssText":["h1"]}}`, "page-scoped selector cssText"},
		{`{"paths":["a"],"each":{"queryParams":["q"]}}`, "page-scoped selector queryParams"},
		{`{"paths":["a"],"each":{"paths":["b"],"dedupe":{}}}`, "dedupe requires each"},
		{`{"paths":["a"],"each":{"paths":["b"],"each":{"paths":["c"]}}}`, ""},
		{`{"paths":["a"],"each":{"paths":["b"],"each":{"paths":["c"],"each":{"paths":["d"]}}}}`, "MaxEachDepth"},
	}
	for _, tc := range cases {
		got := ValidateEachSpec(eachTestSpec(t, tc.spec), 0)
		if tc.want == "" && got != "" {
			t.Errorf("%s: unexpected error %q", tc.spec, got)
		}
		if tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want it to contain %q", tc.spec, got, tc.want)
		}
	}
}

func TestEachEndToEndExecute(t *testing.T) {
	var spec Spec
	raw := `{
		"dsl": 2,
		"source": {"kind": "json"},
		"vars": {
			"labels": {"paths": ["labels"], "each": {"template": "{name} ({catno})", "whenVars": ["name"]}, "join": "; ", "dedupe": {"ignoreCase": true}}
		},
		"emit": {
			"titleTemplate": "Release",
			"bullets": [{"label": "Labels", "template": "{labels}"}]
		}
	}`
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	doc, ok := Execute(spec, Input{Body: `{"labels":[{"name":"Blue Note","catno":"BST 1"},{"name":"BLUE NOTE","catno":"BST 1"},{"name":"<b>Verve</b>","catno":"V-1"}]}`, URL: "https://example.test/r/1"}, ExecuteOptions{})
	if !ok {
		t.Fatal("Execute failed")
	}
	if !strings.Contains(doc.Markdown, "Blue Note (BST 1); ") || strings.Contains(doc.Markdown, "BLUE NOTE") {
		t.Fatalf("markdown = %q", doc.Markdown)
	}
	if strings.Contains(doc.Markdown, "<b>") {
		t.Fatalf("stage 3 sanitizer must still strip element HTML: %q", doc.Markdown)
	}
}

// Every advertised key name must actually be detected, so the lists the hub compiler mirrors
// cannot drift from the struct checks.
func TestEachKeyListsMatchDetection(t *testing.T) {
	probe := map[string]string{
		"embeddedPaths": `["a"]`, "jsonLdPaths": `["a"]`, "allMetaKey": `"a"`, "metaKeys": `["a"]`,
		"cssText": `["h1"]`, "cssAttr": `{"selector":"a","attr":"href"}`, "cssAllText": `{"selector":"li"}`,
		"cssHtmlToMd": `["main"]`, "mainContentMd": `true`, "regexExtract": `{"pattern":"x(y)"}`, "queryParams": `["q"]`,
		"urlPathSegment": `1`, "tocHeading": `"T"`,
		"subField": `"a"`, "subFieldsJoin": `{"fields":["a"],"sep":" "}`, "domObjectScalar": `true`,
		"preferWhere": `{"path":"a","equals":"b"}`, "firstNonMatchingKey": `"x"`,
		"nestedSubValues": `{"arrayPath":"a","subArrayField":"b","valueField":"c"}`,
	}
	for _, k := range eachPageScopedKeyNames {
		v := eachTestSpec(t, `{"`+k+`":`+probe[k]+`}`)
		if got := eachPageScopedKeys(v); len(got) != 1 || got[0] != k {
			t.Errorf("page-scoped key %s detected as %v", k, got)
		}
	}
	for _, k := range eachConflictKeyNames {
		v := eachTestSpec(t, `{"paths":["p"],"each":{"paths":["x"]},"`+k+`":`+probe[k]+`}`)
		if got := eachConflictingKeys(v); len(got) != 1 || got[0] != k {
			t.Errorf("conflict key %s detected as %v", k, got)
		}
	}
}
