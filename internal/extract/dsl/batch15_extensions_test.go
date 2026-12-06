package dsl

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestSectionCollectLinkVarsSplitsJoinedFanOut covers the PRIMITIVES-RFC P5 section extension: a
// `collectLinkVars` item var that `join`s an `each` (or a `[*]` fan-out) contributes each joined item as its
// own link, while a plain item var is still pushed whole.
func TestSectionCollectLinkVarsSplitsJoinedFanOut(t *testing.T) {
	raw := `{
		"source": {"kind": "json"},
		"vars": {"title": {"literal": "Servers"}},
		"emit": {
			"titleTemplate": "{title}",
			"sections": [{
				"arrayPath": "servers",
				"itemVars": {
					"name": {"paths": ["name"]},
					"web": {"paths": ["web"]},
					"remotes": {"paths": ["remotes"], "each": {"paths": ["url"]}, "join": "\n"},
					"mirrors": {"paths": ["mirrors[*]"], "join": "\n"},
					"glued": {"literal": "https://g.example/a\nhttps://g.example/b"}
				},
				"collectLinkVars": ["web", "remotes", "mirrors", "glued"],
				"columns": [{"header": "Name", "template": "{name}"}]
			}]
		}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	body := `{"servers": [
		{"name": "a", "web": "https://a.example/", "remotes": [{"url": "https://r.example/1"}, {"url": "https://r.example/2"}], "mirrors": ["https://m.example/1", "https://m.example/2"]},
		{"name": "b", "remotes": [{"url": "https://r.example/2"}, {"url": "not a url"}, {"url": "https://r.example/3"}]}
	]}`
	doc, ok := Execute(spec, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("Execute failed")
	}
	want := []string{
		"https://a.example/",
		"https://r.example/1", "https://r.example/2",
		"https://m.example/1", "https://m.example/2",
		"https://r.example/3",
	}
	if !reflect.DeepEqual(doc.Links, want) {
		t.Fatalf("links = %#v, want %#v", doc.Links, want)
	}
}

// TestConditionFieldTypes covers the PRIMITIVES-RFC P3 `fieldTypes` leaf option: a value of an unlisted JSON
// type (or a missing value) fails the leaf before `op` runs, and `not` negates the whole leaf.
func TestConditionFieldTypes(t *testing.T) {
	cases := []struct {
		name string
		cond string
		body string
		want bool
	}{
		{"string listed", `{"field":"error","op":"matches","value":"\\S","fieldTypes":["string"]}`, `{"error":"boom"}`, true},
		{"number unlisted", `{"field":"error","op":"truthy","fieldTypes":["string","array","object","bool"]}`, `{"error":42}`, false},
		{"number listed", `{"field":"error","op":"truthy","fieldTypes":["number"]}`, `{"error":42}`, true},
		{"bool listed", `{"field":"error","op":"equals","value":"true","fieldTypes":["bool"]}`, `{"error":true}`, true},
		{"array listed and empty", `{"field":"errors","op":"lenGte","num":1,"fieldTypes":["array","object"]}`, `{"errors":[]}`, false},
		{"object listed", `{"field":"errors","op":"lenGte","num":1,"fieldTypes":["array","object"]}`, `{"errors":{"a":1}}`, true},
		{"missing field", `{"field":"error","op":"exists","fieldTypes":["string"]}`, `{}`, false},
		{"null field", `{"field":"error","op":"exists","fieldTypes":["string"]}`, `{"error":null}`, false},
		{"not negates the typed leaf", `{"field":"error","op":"truthy","fieldTypes":["string"],"not":true}`, `{"error":42}`, true},
		{"nested path", `{"field":"data.status","op":"gte","num":400,"fieldTypes":["number"]}`, `{"data":{"status":"404"}}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var cond ConditionSpec
			if err := json.Unmarshal([]byte(c.cond), &cond); err != nil {
				t.Fatal(err)
			}
			if err := ValidateConditionTree(cond, false); err != nil {
				t.Fatalf("validate: %v", err)
			}
			var obj map[string]any
			if err := json.Unmarshal([]byte(c.body), &obj); err != nil {
				t.Fatal(err)
			}
			if got := evalConditionAny(cond, obj, obj, nil, 0); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}
