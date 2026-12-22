package websearch

import (
	"reflect"
	"testing"
)

func TestNodeRelaySearchReadAndFormat(t *testing.T) {
	if _, ok := ReadNodeRelaySearch("{bad", false); ok {
		t.Fatal("bad JSON should fail")
	}
	if _, ok := ReadNodeRelaySearch(`{"query":"   "}`, false); ok {
		t.Fatal("blank query should fail")
	}
	payload, ok := ReadNodeRelaySearch(`{"query":"edgefetch","maxResults":5,"mode":"serper"}`, true)
	if !ok {
		t.Fatal("valid relay search failed")
	}
	want := map[string]any{"query": "edgefetch", "maxResults": float64(5), "mode": "serper", "visibility": "private"}
	if !reflect.DeepEqual(payload, want) {
		t.Fatalf("ReadNodeRelaySearch = %+v, want %+v", payload, want)
	}
	nonSerper, ok := ReadNodeRelaySearch(`{"query":"edgefetch","mode":"brave"}`, false)
	if !ok || nonSerper["mode"] != nil || nonSerper["visibility"] != nil {
		t.Fatalf("non-serper public relay search = %+v", nonSerper)
	}

	formatted := FormatNodeRelaySearch(200, map[string]any{
		"ok": false,
		"results": []any{
			map[string]any{"title": "T1", "url": "https://a.example/", "content": "S1"},
		},
		"providerErrors": []any{"err1", "err2"},
	})
	if formatted["status"] != 502 || formatted["failedProviders"] != 2 {
		t.Fatalf("FormatNodeRelaySearch 200+ok=false = %+v", formatted)
	}
	resList := formatted["results"].([]map[string]any)
	if len(resList) != 1 || resList[0]["title"] != "T1" || resList[0]["url"] != "https://a.example/" || resList[0]["snippet"] != "S1" {
		t.Fatalf("FormatNodeRelaySearch results = %+v", resList)
	}
}
