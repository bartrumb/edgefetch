package dsl

import (
	"encoding/json"
	"testing"
)

// `{_returned}` / `{_total}` in titleTemplate must survive var expansion and be filled in after
// pagination is resolved; they used to expand to empty strings ("Reports ( of )").
func TestTitleTemplateReturnedTotalPlaceholders(t *testing.T) {
	var spec Spec
	raw := `{
		"dsl": 2,
		"source": {"kind": "json"},
		"emit": {
			"titleTemplate": "Reports ({_returned} of {_total})",
			"sections": [{
				"arrayPath": "items", "limit": 2,
				"itemVars": {"n": {"paths": ["n"]}},
				"columns": [{"header": "N", "template": "{n}"}]
			}],
			"pagination": {"totalFromCollection": true}
		}
	}`
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	doc, ok := Execute(spec, Input{Body: `{"items":[{"n":"a"},{"n":"b"},{"n":"c"}]}`, URL: "https://example.test/"}, ExecuteOptions{})
	if !ok {
		t.Fatal("Execute failed")
	}
	if doc.Title != "Reports (2 of 3)" {
		t.Fatalf("title = %q", doc.Title)
	}

	// A declared var named _total still wins over the placeholder.
	spec.Vars = map[string]VarSpec{"_total": {Literal: "many"}}
	doc, ok = Execute(spec, Input{Body: `{"items":[{"n":"a"}]}`, URL: "https://example.test/"}, ExecuteOptions{})
	if !ok || doc.Title != "Reports (1 of many)" {
		t.Fatalf("title = %q ok=%v", doc.Title, ok)
	}
}
