package dsl

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func mustDecodeSpec(t *testing.T, raw string) Spec {
	t.Helper()
	var s Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("decode: %v\n%s", err, raw)
	}
	return s
}

// resolvedJSON returns the canonical JSON of a decoded spec (map keys sorted by encoding/json).
func resolvedJSON(t *testing.T, s Spec) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSpecDefaultsMergeTable(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		// want is the decoded spec the raw spec must equal after resolution.
		want string
	}{
		{
			name: "variant inherits guard, source, vars and emit",
			raw: `{"defaults":{"guard":{"rejectJsonError":true},"source":{"kind":"json"},
				"vars":{"t":{"paths":["name"]}},"emit":{"titleTemplate":"{t}"}},
				"variants":[{"when":{"hasPath":"a"},"extract":{}}]}`,
			want: `{"variants":[{"when":{"hasPath":"a"},"extract":{"guard":{"rejectJsonError":true},"source":{"kind":"json"},
				"vars":{"t":{"paths":["name"]}},"emit":{"titleTemplate":"{t}"}}}]}`,
		},
		{
			name: "guard and source merge key by key; branch key wins, including false",
			raw: `{"defaults":{"guard":{"rejectJsonError":true,"requireFields":["x"]},"source":{"kind":"json","json":{"rootPath":"data"}}},
				"variants":[{"when":{"hasPath":"a"},"extract":{"source":{"json":{"wrapRootArrayAs":"rows"}},"guard":{"rejectJsonError":false},"emit":{"titleTemplate":"A"}}}]}`,
			want: `{"variants":[{"when":{"hasPath":"a"},"extract":{"source":{"kind":"json","json":{"wrapRootArrayAs":"rows"}},
				"guard":{"rejectJsonError":false,"requireFields":["x"]},"emit":{"titleTemplate":"A"}}}]}`,
		},
		{
			name: "vars and collections merge by entry; branch entry replaces whole entry",
			raw: `{"defaults":{"vars":{"a":{"paths":["a"],"trim":true},"b":{"paths":["b"]}},"collections":{"rows":{"arrayPath":"items","limit":5}}},
				"variants":[{"when":{"hasPath":"a"},"extract":{"source":{"kind":"json"},"vars":{"a":{"paths":["a2"]}},
				"collections":{"rows":{"arrayPath":"data"}},"emit":{"titleTemplate":"{a}"}}}]}`,
			want: `{"variants":[{"when":{"hasPath":"a"},"extract":{"source":{"kind":"json"},"vars":{"a":{"paths":["a2"]},"b":{"paths":["b"]}},
				"collections":{"rows":{"arrayPath":"data"}},"emit":{"titleTemplate":"{a}"}}}]}`,
		},
		{
			name: "emit merges key by key; recordFields and recordTypes by entry; lists replace",
			raw: `{"defaults":{"emit":{"titleTemplate":"{t}","bullets":[{"label":"A","template":"{a}"}],
				"recordFields":{"id":"{id}","name":"{t}"},"recordTypes":{"n":"int"},"linksVars":["u"]}},
				"variants":[{"when":{"hasPath":"a"},"extract":{"source":{"kind":"json"},
				"emit":{"bullets":[{"label":"B","template":"{b}"}],"recordFields":{"name":"{other}"},"recordTypes":{"m":"bool"}}}}]}`,
			want: `{"variants":[{"when":{"hasPath":"a"},"extract":{"source":{"kind":"json"},
				"emit":{"titleTemplate":"{t}","bullets":[{"label":"B","template":"{b}"}],"linksVars":["u"],
				"recordFields":{"id":"{id}","name":"{other}"},"recordTypes":{"m":{"type":"bool"},"n":{"type":"int"}}}}}]}`,
		},
		{
			name: "section defaults reach every section of every branch, after the emit merge",
			raw: `{"defaults":{"emit":{"sections":[{"arrayPath":"rows"}]},
				"section":{"limit":25,"itemVars":{"n":{"paths":["name"]}},"recordFields":{"name":"{n}"},"columns":[{"header":"Name","template":"{n}"}]}},
				"variants":[
				  {"when":{"hasPath":"a"},"extract":{"source":{"kind":"json"}}},
				  {"when":{"hasPath":"b"},"extract":{"source":{"kind":"json"},"emit":{"sections":[{"arrayPath":"b","limit":3,"itemVars":{"x":{"paths":["x"]}}},{"arrayPath":"c"}]}}}]}`,
			want: `{"variants":[
				  {"when":{"hasPath":"a"},"extract":{"source":{"kind":"json"},"emit":{"sections":[{"arrayPath":"rows","limit":25,
				    "itemVars":{"n":{"paths":["name"]}},"recordFields":{"name":"{n}"},"columns":[{"header":"Name","template":"{n}"}]}]}}},
				  {"when":{"hasPath":"b"},"extract":{"source":{"kind":"json"},"emit":{"sections":[
				    {"arrayPath":"b","limit":3,"itemVars":{"n":{"paths":["name"]},"x":{"paths":["x"]}},"recordFields":{"name":"{n}"},"columns":[{"header":"Name","template":"{n}"}]},
				    {"arrayPath":"c","limit":25,"itemVars":{"n":{"paths":["name"]}},"recordFields":{"name":"{n}"},"columns":[{"header":"Name","template":"{n}"}]}]}}}]}`,
		},
		{
			name: "own body inherits when the spec has no variants",
			raw:  `{"defaults":{"section":{"limit":7}},"source":{"kind":"json"},"emit":{"sections":[{"arrayPath":"a"},{"arrayPath":"b","limit":1}]}}`,
			want: `{"source":{"kind":"json"},"emit":{"sections":[{"arrayPath":"a","limit":7},{"arrayPath":"b","limit":1}]}}`,
		},
		{
			name: "dispatch-only spec gets no runnable body from defaults.source",
			raw: `{"defaults":{"source":{"kind":"json"},"emit":{"titleTemplate":"T"}},
				"variants":[{"when":{"hasPath":"a"},"extract":{}}]}`,
			want: `{"variants":[{"when":{"hasPath":"a"},"extract":{"source":{"kind":"json"},"emit":{"titleTemplate":"T"}}}]}`,
		},
		{
			name: "own body with its own source inherits alongside variants",
			raw: `{"defaults":{"emit":{"titleTemplate":"T"}},"source":{"kind":"json"},
				"variants":[{"when":{"hasPath":"a"},"extract":{"source":{"kind":"json"}}}]}`,
			want: `{"source":{"kind":"json"},"emit":{"titleTemplate":"T"},
				"variants":[{"when":{"hasPath":"a"},"extract":{"source":{"kind":"json"},"emit":{"titleTemplate":"T"}}}]}`,
		},
		{
			name: "fallback inherits",
			raw: `{"defaults":{"emit":{"titleTemplate":"T"}},"source":{"kind":"json"},"emit":{"titleTemplate":"Own"},
				"fallback":{"source":{"kind":"html"}}}`,
			want: `{"source":{"kind":"json"},"emit":{"titleTemplate":"Own"},"fallback":{"source":{"kind":"html"},"emit":{"titleTemplate":"T"}}}`,
		},
		{
			name: "nested defaults beat the parent's, and parent defaults flow through nested variants",
			raw: `{"defaults":{"emit":{"titleTemplate":"Outer","descriptionTemplate":"D"}},
				"variants":[{"when":{"hasPath":"a"},"extract":{
				  "defaults":{"emit":{"titleTemplate":"Inner"}},
				  "variants":[{"when":{"hasPath":"b"},"extract":{"source":{"kind":"json"}}}]}}]}`,
			want: `{"variants":[{"when":{"hasPath":"a"},"extract":{
				  "variants":[{"when":{"hasPath":"b"},"extract":{"source":{"kind":"json"},"emit":{"titleTemplate":"Inner","descriptionTemplate":"D"}}}]}}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolvedJSON(t, mustDecodeSpec(t, tc.raw))
			want := resolvedJSON(t, mustDecodeSpec(t, tc.want))
			if got != want {
				t.Fatalf("resolved spec mismatch\n got: %s\nwant: %s", got, want)
			}
			if strings.Contains(got, `"defaults"`) {
				t.Fatalf("defaults survived resolution: %s", got)
			}
		})
	}
}

func TestSpecDefaultsRejects(t *testing.T) {
	cases := map[string]string{
		"unknown key":          `{"defaults":{"variants":[]},"source":{"kind":"json"}}`,
		"non-object block":     `{"defaults":["x"],"source":{"kind":"json"}}`,
		"non-object entry":     `{"defaults":{"emit":"T"},"source":{"kind":"json"}}`,
		"non-object extract":   `{"defaults":{"emit":{}},"variants":[{"when":{},"extract":"x"}]}`,
		"nested non-object":    `{"defaults":{"emit":{}},"variants":[{"when":{},"extract":{"defaults":"x","source":{"kind":"json"}}}]}`,
		"expansion over cap":   `{"defaults":{"vars":{"big":{"literal":"` + strings.Repeat("x", MaxDefaultsExpandedBytes/4) + `"}}},"variants":[` + strings.TrimSuffix(strings.Repeat(`{"when":{},"extract":{}},`, 8), ",") + `]}`,
		"defaults not decoded": `{"defaults":{"guard":{"requireFields":"x"}},"source":{"kind":"json"}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			var s Spec
			if err := json.Unmarshal([]byte(raw), &s); err == nil {
				t.Fatalf("expected an error for %s", name)
			}
		})
	}
}

func TestSpecDefaultsNoDefaultsUnchanged(t *testing.T) {
	// A spec mentioning "defaults" only inside a value must decode exactly like the plain struct.
	raw := `{"source":{"kind":"json"},"vars":{"x":{"literal":"\"defaults\""}},"emit":{"titleTemplate":"{x}"}}`
	type plain Spec
	var want plain
	if err := json.Unmarshal([]byte(raw), &want); err != nil {
		t.Fatal(err)
	}
	got := mustDecodeSpec(t, raw)
	if !reflect.DeepEqual(Spec(want), got) {
		t.Fatalf("got %#v want %#v", got, want)
	}
}

func TestSpecDefaultsResolutionIsIdempotent(t *testing.T) {
	raw := `{"defaults":{"vars":{"t":{"paths":["name"]}},"emit":{"titleTemplate":"{t}","recordFields":{"t":"{t}"}},"section":{"limit":2}},
		"variants":[{"when":{"isArray":"a"},"extract":{"source":{"kind":"json"},"emit":{"sections":[{"arrayPath":"a"}]}}}]}`
	first := resolvedJSON(t, mustDecodeSpec(t, raw))
	second := resolvedJSON(t, mustDecodeSpec(t, first))
	if first != second {
		t.Fatalf("not idempotent:\n%s\n%s", first, second)
	}
}

// TestSpecDefaultsExecuteSharedEmit runs a spec whose two variants share one emit and section through `defaults`.
func TestSpecDefaultsExecuteSharedEmit(t *testing.T) {
	spec := mustDecodeSpec(t, `{
		"defaults": {
			"source": {"kind": "json"},
			"vars": {"first": {"paths": ["rows.0.name"]}},
			"emit": {
				"titleTemplate": "{first}",
				"sections": [{"heading": "Rows", "arrayPath": "rows"}]
			},
			"section": {
				"requireItemVar": "n",
				"itemVars": {"n": {"paths": ["name"], "trim": true}},
				"columns": [{"header": "Name", "template": "{n}"}],
				"recordFields": {"name": "{n}"}
			}
		},
		"variants": [
			{"when": {"isArray": "stores"}, "extract": {"source": {"kind": "json", "json": {"rootPath": "x"}}, "vars": {"first": {"paths": ["stores.0.name"]}},
				"emit": {"sections": [{"heading": "Stores", "arrayPath": "stores"}]}}},
			{"when": {"isArray": "rows"}, "extract": {}}
		]
	}`)
	if spec.Variants[0].Spec.Source.JSON == nil || spec.Variants[0].Spec.Source.JSON.RootPath != "x" {
		t.Fatalf("variant source override lost: %#v", spec.Variants[0].Spec.Source)
	}
	spec.Variants[0].Spec.Source.JSON = nil
	cases := []struct{ body, title, md string }{
		{`{"stores":[{"name":" A "},{"name":"B"}]}`, "A", "# A\n\n## Stores\n\n| Name |\n| --- |\n| A |\n| B |"},
		{`{"rows":[{"name":"C"},{"x":1}]}`, "C", "# C\n\n## Rows\n\n| Name |\n| --- |\n| C |"},
	}
	for _, c := range cases {
		doc, ok := Execute(spec, Input{Body: c.body, URL: "https://example.com/"}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatalf("%s: execute failed", c.body)
		}
		if doc.Title != c.title || doc.Markdown != c.md {
			t.Fatalf("%s: got title %q md %q", c.body, doc.Title, doc.Markdown)
		}
		if len(doc.Records) == 0 || doc.Records[0]["name"] != c.title {
			t.Fatalf("%s: records %#v", c.body, doc.Records)
		}
	}
}
